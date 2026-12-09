// Package sqlmodel 把 .sql 里的 CREATE TABLE 解析成结构体描述，
// 供 emitter 生成 gorm 风格的 model 包（基于 pkg/db 的轻量 ORM）。
//
// 只解析结构（列名、类型、注释、主键），不执行 SQL；建表由生成的
// model/migrations/*.sql 交给 pkg/db.Migrate 完成。
package sqlmodel

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Table 是一张表的结构。
type Table struct {
	Name    string
	Comment string
	Columns []Column
	// PK 是主键列（取第一个）。
	PK string
	// Indexes 是唯一索引覆盖的列组合，供 Get 兜底匹配。
	Indexes [][]string
}

// Type 返回列对应的 Go 类型。
func (c Column) Type() string { return c.GoType }

// Column 是表的一列。
type Column struct {
	Name    string
	Comment string
	// Type 是映射后的 Go 基础类型：uint32 / int64 / string / float64 / bool / []byte。
	GoType string
	// SQLType 是 SQLite 建表时用的类型。
	SQLType string
	NotNull bool
	Default string
	// AutoInc 为真时 Create 不写该列，由数据库自增。
	AutoInc bool
	// InlinePK 表示主键写在列定义里（SQLite 风格）。
	InlinePK bool
}

// ParseDir 解析目录下所有 *.sql（不递归），返回按表名排序的表。
func ParseDir(dir string) ([]Table, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var names []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".sql") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)

	var out []Table
	seen := map[string]bool{}
	for _, name := range names {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		tables, err := Parse(string(data))
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		for _, t := range tables {
			if seen[t.Name] {
				return nil, fmt.Errorf("%s: 表 %q 重复定义", name, t.Name)
			}
			seen[t.Name] = true
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

var createRe = regexp.MustCompile("(?is)CREATE\\s+TABLE\\s+(?:IF\\s+NOT\\s+EXISTS\\s+)?[`\"']?([A-Za-z0-9_]+)[`\"']?\\s*\\((.*?)\\)\\s*(?:ENGINE[^;]*)?;")

// Parse 解析一段 SQL 里的全部 CREATE TABLE。
func Parse(sqlText string) ([]Table, error) {
	var out []Table
	for _, m := range createRe.FindAllStringSubmatch(sqlText, -1) {
		t, err := parseTable(m[1], m[2])
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// parseTable 解析列定义与主键。
//
// 先剥离 `--` 行注释再按顶层逗号切分，否则注释里的逗号
// （如 CHECK (stage IN (1, 2))）会把一条列定义切成两半。
func parseTable(name, body string) (Table, error) {
	t := Table{Name: name}

	clean, comments := stripLineComments(body)
	for _, raw := range splitColumns(clean) {
		line := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(raw), ","))
		if line == "" {
			continue
		}
		upper := strings.ToUpper(line)
		switch {
		case strings.HasPrefix(upper, "PRIMARY KEY"):
			t.PK = firstIdent(line)
			continue
		case strings.HasPrefix(upper, "UNIQUE KEY"), strings.HasPrefix(upper, "UNIQUE INDEX"),
			strings.HasPrefix(upper, "KEY "), strings.HasPrefix(upper, "INDEX "),
			strings.HasPrefix(upper, "CONSTRAINT"), strings.HasPrefix(upper, "FOREIGN KEY"),
			strings.HasPrefix(upper, "CHECK"):
			if strings.HasPrefix(upper, "UNIQUE") {
				if cols := keyColumns(line); len(cols) > 0 {
					t.Indexes = append(t.Indexes, cols)
				}
			}
			continue
		}
		col, err := parseColumn(line)
		if err != nil {
			return Table{}, fmt.Errorf("表 %s: %w", name, err)
		}
		if col.Comment == "" {
			if c, ok := comments[col.Name]; ok {
				col.Comment = c
			}
		}
		t.Columns = append(t.Columns, col)
		if (col.AutoInc || col.InlinePK) && t.PK == "" {
			t.PK = col.Name
		}
	}
	if len(t.Columns) == 0 {
		return Table{}, fmt.Errorf("表 %s 没有列定义", name)
	}
	return t, nil
}

// stripLineComments 去掉 `--` 行注释，并返回「列名 → 该列行尾注释」。
//
// 行尾注释（`col TEXT, -- 说明`）按下一行的首个标识符归属到对应列。
func stripLineComments(body string) (string, map[string]string) {
	comments := map[string]string{}
	var out []string
	pending := "" // 上一行的尾注
	for _, raw := range strings.Split(body, "\n") {
		code, comment := splitLineComment(raw)
		trimmed := strings.TrimSpace(code)
		if trimmed == "" {
			// 纯注释行：留给下一行（下一列）作为说明
			if comment != "" {
				pending = comment
			}
			continue
		}
		// 行尾注释属于本行；单独注释行属于本行（若本行还没有说明）。
		name := firstFieldName(trimmed)
		if name != "" {
			if comment != "" {
				comments[name] = comment
			} else if pending != "" {
				comments[name] = pending
			}
		}
		pending = ""
		out = append(out, code)
	}
	return strings.Join(out, "\n"), comments
}

// firstFieldName 取一行开头的列名（去掉引号）。
func firstFieldName(line string) string {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return ""
	}
	return strings.Trim(fields[0], "`\"")
}

// parseColumn 解析一列。
//
// CHECK 约束不参与建模：SQLite 建表时也不携带（见 sqliteDDL）。
func parseColumn(line string) (Column, error) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return Column{}, fmt.Errorf("无法解析列定义 %q", line)
	}
	name := strings.Trim(fields[0], "`\"")
	upper := strings.ToUpper(line)
	col := Column{
		Name:     name,
		Comment:  commentOf(line),
		NotNull:  strings.Contains(upper, "NOT NULL") || strings.Contains(upper, "PRIMARY KEY"),
		AutoInc:  strings.Contains(upper, "AUTO_INCREMENT") || strings.Contains(upper, "AUTOINCREMENT"),
		InlinePK: strings.Contains(upper, "PRIMARY KEY"),
	}
	col.GoType, col.SQLType = goTypeFor(upper)
	if def := defaultOf(line); def != "" {
		col.Default = def
	}
	return col, nil
}

// goTypeFor 把 SQL 类型映射成 Go 类型 + SQLite 类型。
func goTypeFor(upper string) (goType, sqlType string) {
	i := strings.Index(upper, "`")
	_ = i
	switch {
	case strings.Contains(upper, "TINYINT"), strings.Contains(upper, "SMALLINT"), strings.Contains(upper, "MEDIUMINT"),
		strings.Contains(upper, "BOOL"), strings.Contains(upper, "INT"):
		if strings.Contains(upper, "UNSIGNED") {
			if strings.Contains(upper, "BIGINT") {
				return "uint64", "INTEGER"
			}
			return "uint32", "INTEGER"
		}
		if strings.Contains(upper, "BIGINT") {
			return "int64", "INTEGER"
		}
		return "int32", "INTEGER"
	case strings.Contains(upper, "DECIMAL"), strings.Contains(upper, "NUMERIC"):
		return "float64", "REAL"
	case strings.Contains(upper, "FLOAT"), strings.Contains(upper, "DOUBLE"):
		return "float64", "REAL"
	case strings.Contains(upper, "BLOB"), strings.Contains(upper, "BINARY"):
		return "[]byte", "BLOB"
	case strings.Contains(upper, "DATETIME"), strings.Contains(upper, "TIMESTAMP"), strings.Contains(upper, "DATE"):
		return "int64", "INTEGER"
	}
	return "string", "TEXT"
}

// defaultOf 提取 DEFAULT 值；只保留可直接写进 DDL 的字面量。
func defaultOf(line string) string {
	upper := strings.ToUpper(line)
	i := strings.Index(upper, "DEFAULT ")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[i+len("DEFAULT "):])
	switch {
	case strings.HasPrefix(rest, "'"):
		end := strings.Index(rest[1:], "'")
		if end < 0 {
			return ""
		}
		return "'" + rest[1:end+1] + "'"
	case strings.HasPrefix(rest, "NULL"):
		return ""
	}
	// DEFAULT 1 CHECK (...) —— 只取前面的字面量
	if i := strings.Index(strings.ToUpper(rest), " CHECK"); i > 0 {
		rest = strings.TrimSpace(rest[:i])
	}
	f := strings.Fields(rest)
	if len(f) == 0 {
		return ""
	}
	v := strings.Trim(f[0], ",")
	if v == "" || !isNumber(v) {
		return ""
	}
	return v
}

// isNumber 判断是否是纯数字字面量。
func isNumber(s string) bool {
	if s == "" {
		return false
	}
	for i, r := range s {
		if r == '-' && i == 0 {
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// commentOf 提取 COMMENT '...'。
func commentOf(line string) string {
	upper := strings.ToUpper(line)
	i := strings.Index(upper, "COMMENT ")
	if i < 0 {
		return ""
	}
	rest := strings.TrimSpace(line[i+len("COMMENT "):])
	if !strings.HasPrefix(rest, "'") && !strings.HasPrefix(rest, "\"") {
		return ""
	}
	q := rest[:1]
	end := strings.Index(rest[1:], q)
	if end < 0 {
		return ""
	}
	return rest[1 : end+1]
}

// firstIdent 取 PRIMARY KEY 括号里的第一列。
func firstIdent(line string) string {
	open := strings.Index(line, "(")
	close := strings.LastIndex(line, ")")
	if open < 0 || close <= open {
		return ""
	}
	cols := keyColumns(line)
	if len(cols) == 0 {
		return ""
	}
	return cols[0]
}

// keyColumns 取 KEY (... ) 里的全部列。
func keyColumns(line string) []string {
	open := strings.Index(line, "(")
	close := strings.LastIndex(line, ")")
	if open < 0 || close <= open {
		return nil
	}
	var out []string
	for _, part := range strings.Split(line[open+1:close], ",") {
		part = strings.TrimSpace(part)
		// 去掉长度与升降序：`name`(50) ASC
		if i := strings.IndexAny(part, "( "); i > 0 {
			part = part[:i]
		}
		part = strings.Trim(part, "`\" ")
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}

// splitLineComment 拆出 `--` 行注释（不处理字符串里的 --，DDL 里极少见）。
func splitLineComment(s string) (code, comment string) {
	inSingle := false
	for i := 0; i+1 < len(s); i++ {
		switch s[i] {
		case '\'':
			inSingle = !inSingle
		case '-':
			if !inSingle && s[i+1] == '-' {
				return s[:i], strings.TrimSpace(s[i+2:])
			}
		}
	}
	return s, ""
}

// splitColumns 按顶层逗号切分列定义（忽略括号内的逗号）。
func splitColumns(body string) []string {
	var out []string
	depth := 0
	var cur strings.Builder
	for _, r := range body {
		switch r {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, cur.String())
				cur.Reset()
				continue
			}
		}
		cur.WriteRune(r)
	}
	if s := cur.String(); strings.TrimSpace(s) != "" {
		out = append(out, s)
	}
	return out
}
