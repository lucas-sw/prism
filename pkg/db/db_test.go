package db_test

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	pkgdb "github.com/lucas-sw/prism/pkg/db"
)

// bufLogger 把日志收进内存，便于断言 SQL 日志。
type bufLogger struct {
	mu  sync.Mutex
	buf strings.Builder
}

func (b *bufLogger) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *bufLogger) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func openMemory(t *testing.T, opts ...pkgdb.Option) *pkgdb.DB {
	t.Helper()
	d, err := pkgdb.Open(":memory:", opts...)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func openFile(t *testing.T, opts ...pkgdb.Option) *pkgdb.DB {
	t.Helper()
	d, err := pkgdb.Open(filepath.Join(t.TempDir(), "test.db"), opts...)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { _ = d.Close() })
	return d
}

func mustExec(t *testing.T, d *pkgdb.DB, q string, args ...any) {
	t.Helper()
	if _, err := d.ExecContext(context.Background(), q, args...); err != nil {
		t.Fatalf("exec %q: %v", q, err)
	}
}

func TestOpenRequiresDSN(t *testing.T) {
	if _, err := pkgdb.Open(""); err == nil {
		t.Fatal("空 dsn 应报错")
	}
}

func TestBasicCRUD(t *testing.T) {
	d := openMemory(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL)`)

	res, err := d.ExecContext(ctx, `INSERT INTO t (name) VALUES (?)`, "a")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	if id != 1 {
		t.Fatalf("LastInsertId = %d", id)
	}

	var name string
	if err := d.QueryRowContext(ctx, `SELECT name FROM t WHERE id = ?`, id).Scan(&name); err != nil {
		t.Fatal(err)
	}
	if name != "a" {
		t.Fatalf("name = %q", name)
	}

	rows, err := d.QueryContext(ctx, `SELECT id, name FROM t`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	n := 0
	for rows.Next() {
		var i int64
		var s string
		if err := rows.Scan(&i, &s); err != nil {
			t.Fatal(err)
		}
		n++
	}
	if n != 1 {
		t.Fatalf("行数 = %d", n)
	}
}

func TestTxCommitAndRollback(t *testing.T) {
	d := openMemory(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT)`)

	if err := d.Tx(ctx, func(tx *pkgdb.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO t (id, v) VALUES (?, ?)`, 1, "a"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := count(t, d); got != 1 {
		t.Fatalf("提交后行数 = %d", got)
	}

	want := errors.New("boom")
	if err := d.Tx(ctx, func(tx *pkgdb.Tx) error {
		if _, err := tx.ExecContext(ctx, `INSERT INTO t (id, v) VALUES (?, ?)`, 2, "b"); err != nil {
			return err
		}
		return want
	}); !errors.Is(err, want) {
		t.Fatalf("应返回原错误，实际 %v", err)
	}
	if got := count(t, d); got != 1 {
		t.Fatalf("回滚后行数 = %d", got)
	}
}

func TestTxPanicRollsBack(t *testing.T) {
	d := openMemory(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY)`)

	func() {
		defer func() { _ = recover() }()
		_ = d.Tx(ctx, func(tx *pkgdb.Tx) error {
			_, _ = tx.ExecContext(ctx, `INSERT INTO t (id) VALUES (1)`)
			panic("kaboom")
		})
	}()
	if got := count(t, d); got != 0 {
		t.Fatalf("panic 后应回滚，行数 = %d", got)
	}
}

func count(t *testing.T, d *pkgdb.DB) int {
	t.Helper()
	var n int
	if err := d.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func TestMigrateIdempotent(t *testing.T) {
	log := &bufLogger{}
	d := openMemory(t, pkgdb.WithLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelInfo}))), pkgdb.WithLogSQL(true))
	fsys := fstest.MapFS{
		"001_init.sql":  {Data: []byte("CREATE TABLE a (id INTEGER PRIMARY KEY);")},
		"002_more.sql":  {Data: []byte("CREATE TABLE b (id INTEGER PRIMARY KEY); -- 注释\n")},
		"003_extra.sql": {Data: []byte("CREATE TABLE c (id INTEGER PRIMARY KEY);")},
	}
	ctx := context.Background()
	if err := d.Migrate(ctx, fsys); err != nil {
		t.Fatal(err)
	}
	// 二次迁移应全部 skip 且不报错
	if err := d.Migrate(ctx, fsys); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}

	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM _prism_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("迁移记录 = %d", n)
	}
	out := log.String()
	for _, want := range []string{"op=DDL", "status=applied", "status=skipped", "001_init.sql"} {
		if !strings.Contains(out, want) {
			t.Fatalf("DDL 日志缺少 %q\n%s", want, out)
		}
	}
}

func TestMigrateOrder(t *testing.T) {
	d := openMemory(t)
	// 002 依赖 001 建表，若顺序错会失败
	fsys := fstest.MapFS{
		"001_base.sql": {Data: []byte("CREATE TABLE a (id INTEGER PRIMARY KEY);")},
		"002_idx.sql":  {Data: []byte("CREATE INDEX idx_a ON a (id);")},
	}
	if err := d.Migrate(context.Background(), fsys); err != nil {
		t.Fatalf("迁移顺序错误: %v", err)
	}
}

func TestMigrateFailureStops(t *testing.T) {
	d := openMemory(t)
	fsys := fstest.MapFS{
		"001_ok.sql":    {Data: []byte("CREATE TABLE a (id INTEGER PRIMARY KEY);")},
		"002_bad.sql":   {Data: []byte("THIS IS NOT SQL;")},
		"003_after.sql": {Data: []byte("CREATE TABLE c (id INTEGER PRIMARY KEY);")},
	}
	if err := d.Migrate(context.Background(), fsys); err == nil {
		t.Fatal("坏 DDL 应报错")
	}
	var n int
	if err := d.QueryRowContext(context.Background(), `SELECT COUNT(*) FROM _prism_migrations`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("只应记录已成功的一个，实际 %d", n)
	}
}

func TestSQLSlowLogging(t *testing.T) {
	log := &bufLogger{}
	d := openMemory(t,
		pkgdb.WithLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))),
		pkgdb.WithSlowThreshold(time.Nanosecond),
	)
	mustExec(t, d, `CREATE TABLE t (id INTEGER)`)
	if !strings.Contains(log.String(), "sql slow") {
		t.Fatalf("应输出慢查询告警: %s", log.String())
	}
}

func TestNoLogWhenQuiet(t *testing.T) {
	log := &bufLogger{}
	d := openMemory(t,
		pkgdb.WithLogger(slog.New(slog.NewTextHandler(log, &slog.HandlerOptions{Level: slog.LevelDebug}))),
	)
	mustExec(t, d, `CREATE TABLE t (id INTEGER)`)
	if strings.Contains(log.String(), "op=QUERY") || strings.Contains(log.String(), "op=EXEC") {
		t.Fatalf("未开启 logSQL 时不应逐条打印: %s", log.String())
	}
}

// 文件库：并发写不应出现 SQLITE_BUSY。
func TestConcurrentWriteNoBusy(t *testing.T) {
	d := openFile(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY, v INTEGER)`)

	var errCount atomic.Int64
	var wg sync.WaitGroup
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				id := g*1000 + i
				if _, err := d.ExecContext(ctx, `INSERT INTO t (id, v) VALUES (?, ?)`, id, i); err != nil {
					if strings.Contains(err.Error(), "BUSY") || strings.Contains(err.Error(), "locked") {
						errCount.Add(1)
					}
					return
				}
			}
		}(g)
	}
	wg.Wait()
	if errCount.Load() > 0 {
		t.Fatalf("出现 %d 次锁冲突", errCount.Load())
	}
	var n int
	if err := d.QueryRowContext(ctx, `SELECT COUNT(*) FROM t`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 400 {
		t.Fatalf("写入行数 = %d", n)
	}
}

// 文件库：并发读走读池，不应被写阻塞。
func TestConcurrentReadWhileWrite(t *testing.T) {
	d := openFile(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY, v INTEGER)`)
	for i := 0; i < 100; i++ {
		mustExec(t, d, `INSERT INTO t (id, v) VALUES (?, ?)`, i, i)
	}

	var wg sync.WaitGroup
	stop := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
			}
			var n int
			_ = d.QueryRowContext(ctx, `SELECT COUNT(*) FROM t`).Scan(&n)
		}
	}()
	for i := 100; i < 300; i++ {
		mustExec(t, d, `INSERT INTO t (id, v) VALUES (?, ?)`, i, i)
	}
	close(stop)
	wg.Wait()
}

func TestTxUsesExecutor(t *testing.T) {
	d := openMemory(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY)`)

	// *Tx 满足 Executor，可在事务内复用生成的 Repo
	var exec pkgdb.Executor = (*pkgdb.Tx)(nil)
	_ = exec
	if err := d.Tx(ctx, func(tx *pkgdb.Tx) error {
		var e pkgdb.Executor = tx
		_, err := e.ExecContext(ctx, `INSERT INTO t (id) VALUES (?)`, 1)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if got := count(t, d); got != 1 {
		t.Fatalf("行数 = %d", got)
	}
}

func TestBuilderClauses(t *testing.T) {
	exprs := []pkgdb.Expr{
		pkgdb.Int64Col{Name: "id"}.Gt(10),
		pkgdb.StringCol{Name: "name"}.Eq("x"),
	}
	where, args := pkgdb.WhereClause(exprs)
	if !strings.Contains(where, "id > ?") || !strings.Contains(where, "name = ?") {
		t.Fatalf("where = %q", where)
	}
	if len(args) != 2 {
		t.Fatalf("args = %v", args)
	}

	if where, _ := pkgdb.WhereClause(nil); where != "" {
		t.Fatalf("无条件时应为空，实际 %q", where)
	}
	if o := pkgdb.Or(); o.SQL != "1=0" {
		t.Fatalf("空 Or 应为恒假，实际 %q", o.SQL)
	}
	if a := pkgdb.And(); a.SQL != "1=1" {
		t.Fatalf("空 And 应为恒真，实际 %q", a.SQL)
	}
	if got := pkgdb.OrderClause([]pkgdb.Order{pkgdb.Int64Col{Name: "id"}.Desc()}); got != " ORDER BY id DESC" {
		t.Fatalf("order = %q", got)
	}
	lim, largs := pkgdb.LimitClause(20, 5)
	if lim != " LIMIT ? OFFSET ?" || len(largs) != 2 {
		t.Fatalf("limit = %q %v", lim, largs)
	}
	col := pkgdb.Int64Col{Name: "id"}
	if in := col.In(1, 2); in.SQL != "id IN (?,?)" {
		t.Fatalf("in = %q", in.SQL)
	}
}

func TestQueryWithBuilder(t *testing.T) {
	d := openMemory(t)
	ctx := context.Background()
	mustExec(t, d, `CREATE TABLE t (id INTEGER PRIMARY KEY, name TEXT)`)

	for i := 1; i <= 5; i++ {
		name := "a"
		if i%2 == 0 {
			name = "b"
		}
		mustExec(t, d, `INSERT INTO t (id, name) VALUES (?, ?)`, i, name)
	}

	where, args := pkgdb.WhereClause([]pkgdb.Expr{pkgdb.StringCol{Name: "name"}.Eq("b")})
	order := pkgdb.OrderClause([]pkgdb.Order{pkgdb.Int64Col{Name: "id"}.Desc()})
	lim, largs := pkgdb.LimitClause(2, 0)
	q := `SELECT id FROM t` + where + order + lim
	rows, err := d.QueryContext(ctx, q, append(args, largs...)...)
	if err != nil {
		t.Fatalf("query %q: %v", q, err)
	}
	defer func() { _ = rows.Close() }()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if len(ids) != 2 || ids[0] != 4 || ids[1] != 2 {
		t.Fatalf("结果 = %v", ids)
	}
}

func TestOpenCreatesParentDir(t *testing.T) {
	dir := t.TempDir()
	dsn := filepath.Join(dir, "a", "b", "test.db")
	d, err := pkgdb.Open(dsn)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer func() { _ = d.Close() }()
	if _, err := os.Stat(dsn); err != nil {
		t.Fatalf("数据库文件未创建: %v", err)
	}
}
