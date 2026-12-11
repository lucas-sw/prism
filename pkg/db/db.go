// Package db 提供高性能 SQLite 引擎：读写分离连接池、PRAGMA 调优、
// 事务与 slog SQL 日志。
//
// 设计约束：
//   - 只依赖标准库与纯 Go 的 SQLite 驱动，无 CGO；
//   - 不引入任何 ORM 框架，强类型 DAO 由代码生成器产出；
//   - 不感知 Prism 的协议与运行时，可独立使用。
package db

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/observe"
	"github.com/lucas-sw/prism/pkg/trace"
	"log/slog"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite" // 纯 Go SQLite 驱动，注册名为 "sqlite"
)

// 默认参数。
const (
	defaultSlowThreshold = 200 * time.Millisecond
	defaultBusyTimeout   = 5 * time.Second
	minReadConns         = 2
)

// Executor 是 *DB 与 *Tx 的公共接口，生成的 Repo 只依赖它，
// 因此 db.Tx 内部可以直接复用全部强类型 Repo。
type Executor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// Option 配置 DB。
type Option func(*options)

type options struct {
	logger   *slog.Logger
	logSQL   bool
	slow     time.Duration
	maxReads int
	busy     time.Duration
}

// WithLogger 设置日志器。
func WithLogger(l *slog.Logger) Option {
	return func(o *options) {
		if l != nil {
			o.logger = l
		}
	}
}

// WithLogSQL 控制是否逐条打印 SQL（含参数）。
func WithLogSQL(enabled bool) Option { return func(o *options) { o.logSQL = enabled } }

// WithSlowThreshold 设置慢查询阈值，超过后升级为 WARN。
func WithSlowThreshold(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.slow = d
		}
	}
}

// WithMaxReadConns 设置读连接池上限；<=0 时按 CPU 核数自动取值。
func WithMaxReadConns(n int) Option { return func(o *options) { o.maxReads = n } }

// WithBusyTimeout 设置锁等待超时。
func WithBusyTimeout(d time.Duration) Option {
	return func(o *options) {
		if d > 0 {
			o.busy = d
		}
	}
}

// DB 是 SQLite 引擎。写池单连接彻底避免 SQLITE_BUSY，读池多连接并发。
type DB struct {
	writer *sql.DB
	reader *sql.DB

	opts options
	mu   sync.Mutex
}

// Open 打开数据库。dsn 为文件路径或 ":memory:"。
func Open(dsn string, opts ...Option) (*DB, error) {
	if dsn == "" {
		return nil, errors.New("prism/db: dsn is required")
	}
	o := options{logger: slog.New(slog.NewTextHandler(discard{}, nil)), slow: defaultSlowThreshold, busy: defaultBusyTimeout}
	for _, fn := range opts {
		fn(&o)
	}
	if o.maxReads <= 0 {
		o.maxReads = runtime.NumCPU()
		if o.maxReads < minReadConns {
			o.maxReads = minReadConns
		}
	}

	memory := isMemory(dsn)
	writer, err := openPool(dsn, 1, 1, o, true)
	if err != nil {
		return nil, err
	}
	if memory {
		// 内存库必须共用同一连接，否则每个连接看到的是不同数据库
		return &DB{writer: writer, reader: writer, opts: o}, nil
	}
	reader, err := openPool(dsn, o.maxReads, o.maxReads, o, false)
	if err != nil {
		_ = writer.Close()
		return nil, err
	}
	return &DB{writer: writer, reader: reader, opts: o}, nil
}

// openPool 建池并应用 PRAGMA。
func openPool(dsn string, maxOpen, maxIdle int, o options, writer bool) (*sql.DB, error) {
	if !isMemory(dsn) {
		if dir := filepath.Dir(dsn); dir != "" && dir != "." {
			if err := mkdirAll(dir); err != nil {
				return nil, err
			}
		}
	}
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, fmt.Errorf("prism/db: open: %w", err)
	}
	d.SetMaxOpenConns(maxOpen)
	d.SetMaxIdleConns(maxIdle)
	d.SetConnMaxLifetime(0)

	if err := applyPragmas(d, o.busy, writer); err != nil {
		_ = d.Close()
		return nil, err
	}
	return d, nil
}

// applyPragmas 应用连接级 PRAGMA。
// 内存库跳过 WAL（无意义且会报错）；读池不再改 journal_mode，避免额外写锁。
func applyPragmas(d *sql.DB, busy time.Duration, writer bool) error {
	stmts := []string{
		fmt.Sprintf("PRAGMA busy_timeout = %d;", busy.Milliseconds()),
		"PRAGMA foreign_keys = ON;",
		"PRAGMA temp_store = MEMORY;",
		"PRAGMA cache_size = -64000;",
	}
	if writer {
		stmts = append([]string{
			"PRAGMA journal_mode = WAL;",
			"PRAGMA synchronous = NORMAL;",
		}, stmts...)
	}
	for _, s := range stmts {
		if _, err := d.Exec(s); err != nil {
			// 内存库对 journal_mode 会返回错误，忽略这一条
			if strings.Contains(s, "journal_mode") {
				continue
			}
			return fmt.Errorf("prism/db: pragma %q: %w", s, err)
		}
	}
	return nil
}

func isMemory(dsn string) bool {
	return dsn == ":memory:" || strings.Contains(dsn, "mode=memory")
}

// Close 关闭读写连接池。
func (d *DB) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	err := d.writer.Close()
	if d.reader != nil && d.reader != d.writer {
		if e := d.reader.Close(); e != nil && err == nil {
			err = e
		}
	}
	return err
}

// Writer 返回写连接池（单连接），供迁移等需要显式串行的场景使用。
func (d *DB) Writer() *sql.DB { return d.writer }

// Reader 返回读连接池。
func (d *DB) Reader() *sql.DB { return d.reader }

// QueryContext 走读池。
func (d *DB) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return d.query(ctx, d.reader, query, args...)
}

// QueryRowContext 走读池。
func (d *DB) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return d.reader.QueryRowContext(ctx, query, args...)
}

// ExecContext 走写池。
func (d *DB) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return d.exec(ctx, d.writer, query, args...)
}

// Tx 在写池上开启事务；fn 返回错误或 panic 时自动回滚。
func (d *DB) Tx(ctx context.Context, fn func(tx *Tx) error) (err error) {
	start := time.Now()
	d.logSQLf("TX", "begin", nil, 0, nil)

	t, beginErr := d.writer.BeginTx(ctx, nil)
	if beginErr != nil {
		d.logSQLf("TX", "begin", nil, time.Since(start), beginErr)
		return fmt.Errorf("prism/db: begin tx: %w", beginErr)
	}
	tx := &Tx{tx: t, db: d}
	defer func() {
		if rec := recover(); rec != nil {
			_ = tx.Rollback()
			panic(rec)
		}
		if err != nil {
			_ = tx.Rollback()
			d.logSQLf("TX", "rollback", nil, time.Since(start), err)
			return
		}
		if cerr := tx.Commit(); cerr != nil {
			err = cerr
			d.logSQLf("TX", "commit", nil, time.Since(start), cerr)
			return
		}
		d.logSQLf("TX", "commit", nil, time.Since(start), nil)
	}()
	return fn(tx)
}

// Tx 是事务执行器，实现 Executor，因此可以在事务内复用生成的 Repo。
type Tx struct {
	tx *sql.Tx
	db *DB
}

// Commit 提交事务。
func (t *Tx) Commit() error {
	if err := t.tx.Commit(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("prism/db: commit: %w", err)
	}
	return nil
}

// Rollback 回滚事务，已结束的事务不报错。
func (t *Tx) Rollback() error {
	if err := t.tx.Rollback(); err != nil && !errors.Is(err, sql.ErrTxDone) {
		return fmt.Errorf("prism/db: rollback: %w", err)
	}
	return nil
}

func (t *Tx) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	return t.db.query(ctx, t.tx, query, args...)
}

func (t *Tx) QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row {
	return t.tx.QueryRowContext(ctx, query, args...)
}

func (t *Tx) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	return t.db.exec(ctx, t.tx, query, args...)
}

// query 统一记录 QUERY 日志。
func (d *DB) query(ctx context.Context, q querier, query string, args ...any) (*sql.Rows, error) {
	start := time.Now()
	rows, err := q.QueryContext(ctx, query, args...)
	dur := time.Since(start)
	d.logSQLf("QUERY", query, args, dur, err)
	emitObserve(ctx, "query", query, dur, err)
	return rows, err
}

// exec 统一记录 EXEC 日志与影响行数。
func (d *DB) exec(ctx context.Context, q querier, query string, args ...any) (sql.Result, error) {
	start := time.Now()
	res, err := q.ExecContext(ctx, query, args...)
	dur := time.Since(start)
	emitObserve(ctx, "exec", query, dur, err)
	if err != nil {
		d.logSQLf("EXEC", query, args, dur, err)
		return res, err
	}
	if d.needLog(dur) {
		n, _ := res.RowsAffected()
		d.logSQLf("EXEC", query, args, dur, nil, "rows_affected", n)
	}
	return res, nil
}

// emitObserve 把一次 SQL 交给观测总线。
//
// 与 logSQLf 的分工：logSQLf 是 db 自己的可读日志（受 logSQL / 慢阈值控制），
// emitObserve 是给采集端的事实（每次都发，级别为 debug，慢查询由 Hook 升级）。
func emitObserve(ctx context.Context, op, sqlText string, dur time.Duration, err error) {
	if !observe.Active() {
		return
	}
	observe.Emit(observe.Op{
		Component: "db",
		Name:      op,
		TraceID:   trace.From(ctx),
		Duration:  dur,
		Err:       err,
		Level:     log.Debug,
		Slow:      defaultSlowThreshold,
		Fields: []log.Field{
			log.Str("sql", oneLine(sqlText)),
		},
	})
}

type querier interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

// needLog 决定是否需要输出日志；未开启 logSQL 且未超慢阈值时零开销。
func (d *DB) needLog(dur time.Duration) bool {
	return d.opts.logSQL || dur >= d.opts.slow
}

// logSQLf 输出结构化 SQL 日志；慢查询升级为 WARN。
func (d *DB) logSQLf(op, sqlText string, args []any, dur time.Duration, err error, extra ...any) {
	slow := dur >= d.opts.slow
	if !d.opts.logSQL && !slow && err == nil {
		return
	}
	attrs := []any{"op", op, "sql", oneLine(sqlText), "duration", dur.String()}
	if len(args) > 0 {
		attrs = append(attrs, "args", formatArgs(args))
	}
	attrs = append(attrs, extra...)
	if err != nil {
		attrs = append(attrs, "err", err)
		d.opts.logger.Error("sql", attrs...)
		return
	}
	if slow {
		d.opts.logger.Warn("sql slow", append(attrs, "slow_threshold", d.opts.slow.String())...)
		return
	}
	d.opts.logger.Info("sql", attrs...)
}

// oneLine 把 SQL 压成单行并折叠连续空白，避免日志出现大段空格或换行。
func oneLine(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		if r == '\n' || r == '\r' || r == '\t' || r == ' ' {
			space = true
			continue
		}
		if space && b.Len() > 0 {
			b.WriteByte(' ')
		}
		space = false
		b.WriteRune(r)
	}
	return b.String()
}

// formatArgs 只在真正需要日志时才格式化参数。
func formatArgs(args []any) string {
	var b strings.Builder
	b.Grow(len(args) * 8)
	for i, a := range args {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%v", a)
	}
	return b.String()
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }
