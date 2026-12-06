package db

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strings"
	"time"
)

// migrationTable 记录已执行过的 DDL 文件。
const migrationTable = `CREATE TABLE IF NOT EXISTS _prism_migrations (
    version TEXT PRIMARY KEY,
    applied_at INTEGER NOT NULL
);`

// Migrate 按文件名词典序执行 fsys 下所有 .sql，已执行的跳过。
// 每个文件在独立事务内执行，失败即中止并回滚该文件。
func (d *DB) Migrate(ctx context.Context, fsys fs.FS) error {
	if fsys == nil {
		return fmt.Errorf("prism/db: migrate: nil fs")
	}
	if _, err := d.writer.ExecContext(ctx, migrationTable); err != nil {
		return fmt.Errorf("prism/db: migrate: create version table: %w", err)
	}

	files, err := sqlFiles(fsys)
	if err != nil {
		return err
	}
	if len(files) == 0 {
		return nil
	}

	applied, err := d.appliedVersions(ctx)
	if err != nil {
		return err
	}

	for _, name := range files {
		if applied[name] {
			d.logSQLf("DDL", "", nil, 0, nil, "file", name, "status", "skipped")
			continue
		}
		body, err := fs.ReadFile(fsys, name)
		if err != nil {
			return fmt.Errorf("prism/db: migrate: read %s: %w", name, err)
		}
		if err := d.applyOne(ctx, name, string(body)); err != nil {
			d.logSQLf("DDL", "", nil, 0, err, "file", name, "status", "failed")
			return err
		}
	}
	return nil
}

// applyOne 在单事务内执行一个 DDL 文件并登记版本。
func (d *DB) applyOne(ctx context.Context, name, body string) error {
	tx, err := d.writer.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("prism/db: migrate %s: begin: %w", name, err)
	}
	defer func() { _ = tx.Rollback() }()

	for i, stmt := range splitStatements(body) {
		start := time.Now()
		if _, err := tx.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("prism/db: migrate %s: %w", name, err)
		}
		// 逐条 DDL 打印，便于确认建表细节
		d.logSQLf("DDL", stmt, nil, time.Since(start), nil, "file", name, "stmt", i+1, "status", "applied")
	}
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO _prism_migrations (version, applied_at) VALUES (?, ?)`,
		name, time.Now().UnixMilli()); err != nil {
		return fmt.Errorf("prism/db: migrate %s: record: %w", name, err)
	}
	if err := tx.Commit(); err != nil {
		return fmt.Errorf("prism/db: migrate %s: commit: %w", name, err)
	}
	return nil
}

// appliedVersions 读取已执行的文件名集合。
func (d *DB) appliedVersions(ctx context.Context) (map[string]bool, error) {
	rows, err := d.writer.QueryContext(ctx, `SELECT version FROM _prism_migrations`)
	if err != nil {
		return nil, fmt.Errorf("prism/db: migrate: read versions: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := map[string]bool{}
	for rows.Next() {
		var v string
		if err := rows.Scan(&v); err != nil {
			return nil, fmt.Errorf("prism/db: migrate: scan version: %w", err)
		}
		out[v] = true
	}
	return out, rows.Err()
}

// sqlFiles 列出 .sql 文件并按词典序排序。
func sqlFiles(fsys fs.FS) ([]string, error) {
	var out []string
	err := fs.WalkDir(fsys, ".", func(path string, e fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			return nil
		}
		out = append(out, path)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("prism/db: migrate: walk: %w", err)
	}
	sort.Strings(out)
	return out, nil
}

// splitStatements 按分号切分语句，跳过注释与字符串内的分号。
func splitStatements(body string) []string {
	var out []string
	var b strings.Builder
	inSingle, inDouble, inLine, inBlock := false, false, false, false
	for i := 0; i < len(body); i++ {
		c := body[i]
		switch {
		case inLine:
			if c == '\n' {
				inLine = false
				b.WriteByte(c)
			}
			continue
		case inBlock:
			if c == '*' && i+1 < len(body) && body[i+1] == '/' {
				inBlock = false
				i++
			}
			continue
		case inSingle:
			b.WriteByte(c)
			if c == '\'' {
				inSingle = false
			}
			continue
		case inDouble:
			b.WriteByte(c)
			if c == '"' {
				inDouble = false
			}
			continue
		}
		switch c {
		case '-':
			if i+1 < len(body) && body[i+1] == '-' {
				inLine = true
				i++
				continue
			}
			b.WriteByte(c)
		case '/':
			if i+1 < len(body) && body[i+1] == '*' {
				inBlock = true
				i++
				continue
			}
			b.WriteByte(c)
		case '\'':
			inSingle = true
			b.WriteByte(c)
		case '"':
			inDouble = true
			b.WriteByte(c)
		case ';':
			if s := strings.TrimSpace(b.String()); s != "" {
				out = append(out, s)
			}
			b.Reset()
		default:
			b.WriteByte(c)
		}
	}
	if s := strings.TrimSpace(b.String()); s != "" {
		out = append(out, s)
	}
	return out
}

var _ = sql.ErrNoRows
