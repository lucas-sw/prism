package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Table 是从 DDL 解析出的表结构。
type Table struct {
	Name    string
	GoName  string
	Columns []Column
}

// Column 是表的一列。
type Column struct {
	Name     string
	GoName   string
	GoType   string
	IsPK     bool
	AutoIncr bool
}

// Pk 返回主键列，没有则返回 nil。
func (t Table) Pk() *Column {
	for i := range t.Columns {
		if t.Columns[i].IsPK {
			return &t.Columns[i]
		}
	}
	return nil
}

// NonPk 返回非主键列。
func (t Table) NonPk() []Column {
	var out []Column
	for _, c := range t.Columns {
		if !c.IsPK {
			out = append(out, c)
		}
	}
	return out
}

// colConst 返回列对象变量名后缀。
func (c Column) colVar() string { return goExported(c.Name) }

// colType 返回该列在 pkg/db 中的强类型列类型。
func (c Column) colType() string {
	switch c.GoType {
	case "int64":
		return "Int64Col"
	case "string":
		return "StringCol"
	case "float64":
		return "Float64Col"
	case "bool":
		return "BoolCol"
	case "[]byte":
		return "BytesCol"
	}
	return "StringCol"
}

// loadTables 读取 ddl 目录下的全部 .sql 并解析 CREATE TABLE。
func loadTables(dir string) ([]Table, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	var files []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
			continue
		}
		files = append(files, e.Name())
	}
	sort.Strings(files)

	var tables []Table
	seen := map[string]bool{}
	for _, name := range files {
		body, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			return nil, err
		}
		for _, t := range parseCreateTables(string(body)) {
			if seen[t.Name] {
				return nil, fmt.Errorf("prism/gen: duplicate table %q in %s", t.Name, name)
			}
			seen[t.Name] = true
			tables = append(tables, t)
		}
	}
	return tables, nil
}

// createTableRE 匹配 CREATE TABLE 头部；后续用括号配平提取列定义。
var createTablePrefix = "CREATE TABLE"

// parseCreateTables 解析一段 SQL 中的全部 CREATE TABLE。
func parseCreateTables(sql string) []Table {
	var out []Table
	up := strings.ToUpper(sql)
	for i := 0; ; {
		idx := strings.Index(up[i:], createTablePrefix)
		if idx < 0 {
			break
		}
		pos := i + idx
		rest := sql[pos+len(createTablePrefix):]
		upRest := up[pos+len(createTablePrefix):]

		// 跳过 IF NOT EXISTS
		trimmed := strings.TrimLeft(rest, " \t\r\n")
		upTrimmed := strings.TrimLeft(upRest, " \t\r\n")
		if strings.HasPrefix(upTrimmed, "IF NOT EXISTS") {
			trimmed = strings.TrimLeft(trimmed[len("IF NOT EXISTS"):], " \t\r\n")
		}
		open := strings.Index(trimmed, "(")
		if open < 0 {
			i = pos + len(createTablePrefix)
			continue
		}
		tableName := strings.TrimSpace(trimmed[:open])
		tableName = strings.Trim(tableName, "`\"[]")
		body, consumed, ok := extractParenBody(trimmed[open:])
		if !ok {
			break
		}
		if t, ok := parseTableBody(tableName, body); ok {
			out = append(out, t)
		}
		// 从原串推进
		offset := pos + len(createTablePrefix) + (len(rest) - len(trimmed)) + open + consumed
		if offset <= i {
			offset = i + 1
		}
		i = offset
	}
	return out
}

// extractParenBody 从以 '(' 开头的串中提取括号内内容，返回内容与消耗长度。
func extractParenBody(s string) (string, int, bool) {
	depth := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
			if depth == 1 {
				continue
			}
		case ')':
			depth--
			if depth == 0 {
				return s[1:i], i + 1, true
			}
		}
	}
	return "", 0, false
}

// parseTableBody 解析列定义；表级约束整行忽略。
func parseTableBody(tableName, body string) (Table, bool) {
	t := Table{Name: tableName, GoName: goExported(tableName)}
	for _, line := range splitTopLevel(body) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		up := strings.ToUpper(line)
		if strings.HasPrefix(up, "PRIMARY KEY") || strings.HasPrefix(up, "UNIQUE") ||
			strings.HasPrefix(up, "FOREIGN KEY") || strings.HasPrefix(up, "CONSTRAINT") ||
			strings.HasPrefix(up, "CHECK") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		name := strings.Trim(fields[0], "`\"[]")
		typ := strings.ToUpper(fields[1])
		col := Column{Name: name, GoName: goExported(name), GoType: goTypeOf(typ)}
		if strings.Contains(up, "PRIMARY KEY") {
			col.IsPK = true
		}
		if strings.Contains(up, "AUTOINCREMENT") {
			col.AutoIncr = true
		}
		t.Columns = append(t.Columns, col)
	}
	return t, len(t.Columns) > 0
}

// splitTopLevel 按顶层逗号切分（忽略括号内逗号）。
func splitTopLevel(s string) []string {
	var out []string
	depth := 0
	start := 0
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '(':
			depth++
		case ')':
			if depth > 0 {
				depth--
			}
		case ',':
			if depth == 0 {
				out = append(out, s[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, s[start:])
	return out
}

// goTypeOf 把 SQLite 类型映射到 Go 类型。
func goTypeOf(sqliteType string) string {
	t := strings.ToUpper(sqliteType)
	switch {
	case strings.Contains(t, "INT"):
		return "int64"
	case strings.Contains(t, "CHAR"), strings.Contains(t, "TEXT"), strings.Contains(t, "CLOB"):
		return "string"
	case strings.Contains(t, "REAL"), strings.Contains(t, "FLOA"), strings.Contains(t, "DOUB"), strings.Contains(t, "NUMERIC"), strings.Contains(t, "DECIMAL"):
		return "float64"
	case strings.Contains(t, "BLOB"):
		return "[]byte"
	case strings.Contains(t, "BOOL"):
		return "bool"
	case strings.Contains(t, "DATE"), strings.Contains(t, "TIME"):
		return "string"
	}
	return "string"
}
