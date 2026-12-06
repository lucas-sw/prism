package db

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Expr 是一个 SQL 条件片段及其参数。
type Expr struct {
	SQL  string
	Args []any
}

// Order 是一个排序片段，如 "id DESC"。
type Order struct{ SQL string }

// Raw 构造原样条件。
func Raw(sql string, args ...any) Expr { return Expr{SQL: sql, Args: args} }

// And 用 AND 连接多个条件；空列表返回恒真。
func And(exprs ...Expr) Expr { return joinExprs(" AND ", exprs) }

// Or 用 OR 连接多个条件；空列表返回恒假。
func Or(exprs ...Expr) Expr { return joinExprs(" OR ", exprs) }

func joinExprs(sep string, exprs []Expr) Expr {
	var cleaned []Expr
	for _, e := range exprs {
		if e.SQL != "" {
			cleaned = append(cleaned, e)
		}
	}
	switch len(cleaned) {
	case 0:
		if sep == " AND " {
			return Expr{SQL: "1=1"}
		}
		return Expr{SQL: "1=0"}
	case 1:
		return cleaned[0]
	}
	var b strings.Builder
	var args []any
	b.WriteString("(")
	for i, e := range cleaned {
		if i > 0 {
			b.WriteString(sep)
		}
		b.WriteString(e.SQL)
		args = append(args, e.Args...)
	}
	b.WriteString(")")
	return Expr{SQL: b.String(), Args: args}
}

// WhereClause 把条件拼成 " WHERE ..." 前缀（无条件时为空串）。
func WhereClause(exprs []Expr) (string, []any) {
	cond := And(exprs...)
	if cond.SQL == "1=1" {
		return "", nil
	}
	return " WHERE " + cond.SQL, cond.Args
}

// OrderClause 把排序拼成 " ORDER BY ..." 前缀（无排序时为空串）。
func OrderClause(orders []Order) string {
	var parts []string
	for _, o := range orders {
		if o.SQL != "" {
			parts = append(parts, o.SQL)
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " ORDER BY " + strings.Join(parts, ", ")
}

// Placeholders 生成 n 个以逗号分隔的 ? 占位符。
func Placeholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

// ---------------------------------------------------------------------------
// 强类型列
// ---------------------------------------------------------------------------

// Int64Col 是整数列。
type Int64Col struct{ Name string }

func (c Int64Col) Eq(v int64) Expr {
	return Expr{SQL: c.Name + " = ?", Args: []any{v}}
}
func (c Int64Col) Neq(v int64) Expr {
	return Expr{SQL: c.Name + " <> ?", Args: []any{v}}
}
func (c Int64Col) Gt(v int64) Expr {
	return Expr{SQL: c.Name + " > ?", Args: []any{v}}
}
func (c Int64Col) Gte(v int64) Expr {
	return Expr{SQL: c.Name + " >= ?", Args: []any{v}}
}
func (c Int64Col) Lt(v int64) Expr {
	return Expr{SQL: c.Name + " < ?", Args: []any{v}}
}
func (c Int64Col) Lte(v int64) Expr {
	return Expr{SQL: c.Name + " <= ?", Args: []any{v}}
}
func (c Int64Col) In(vals ...int64) Expr {
	if len(vals) == 0 {
		return Expr{SQL: "1=0"}
	}
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return Expr{SQL: c.Name + " IN (" + Placeholders(len(vals)) + ")", Args: args}
}
func (c Int64Col) IsNull() Expr    { return Expr{SQL: c.Name + " IS NULL"} }
func (c Int64Col) IsNotNull() Expr { return Expr{SQL: c.Name + " IS NOT NULL"} }
func (c Int64Col) Asc() Order      { return Order{SQL: c.Name + " ASC"} }
func (c Int64Col) Desc() Order     { return Order{SQL: c.Name + " DESC"} }

// StringCol 是文本列。
type StringCol struct{ Name string }

func (c StringCol) Eq(v string) Expr {
	return Expr{SQL: c.Name + " = ?", Args: []any{v}}
}
func (c StringCol) Neq(v string) Expr {
	return Expr{SQL: c.Name + " <> ?", Args: []any{v}}
}
func (c StringCol) Like(v string) Expr {
	return Expr{SQL: c.Name + " LIKE ?", Args: []any{v}}
}
func (c StringCol) In(vals ...string) Expr {
	if len(vals) == 0 {
		return Expr{SQL: "1=0"}
	}
	args := make([]any, len(vals))
	for i, v := range vals {
		args[i] = v
	}
	return Expr{SQL: c.Name + " IN (" + Placeholders(len(vals)) + ")", Args: args}
}
func (c StringCol) IsNull() Expr    { return Expr{SQL: c.Name + " IS NULL"} }
func (c StringCol) IsNotNull() Expr { return Expr{SQL: c.Name + " IS NOT NULL"} }
func (c StringCol) Asc() Order      { return Order{SQL: c.Name + " ASC"} }
func (c StringCol) Desc() Order     { return Order{SQL: c.Name + " DESC"} }

// Float64Col 是浮点列。
type Float64Col struct{ Name string }

func (c Float64Col) Eq(v float64) Expr {
	return Expr{SQL: c.Name + " = ?", Args: []any{v}}
}
func (c Float64Col) Neq(v float64) Expr {
	return Expr{SQL: c.Name + " <> ?", Args: []any{v}}
}
func (c Float64Col) Gt(v float64) Expr {
	return Expr{SQL: c.Name + " > ?", Args: []any{v}}
}
func (c Float64Col) Gte(v float64) Expr {
	return Expr{SQL: c.Name + " >= ?", Args: []any{v}}
}
func (c Float64Col) Lt(v float64) Expr {
	return Expr{SQL: c.Name + " < ?", Args: []any{v}}
}
func (c Float64Col) Lte(v float64) Expr {
	return Expr{SQL: c.Name + " <= ?", Args: []any{v}}
}
func (c Float64Col) IsNull() Expr    { return Expr{SQL: c.Name + " IS NULL"} }
func (c Float64Col) IsNotNull() Expr { return Expr{SQL: c.Name + " IS NOT NULL"} }
func (c Float64Col) Asc() Order      { return Order{SQL: c.Name + " ASC"} }
func (c Float64Col) Desc() Order     { return Order{SQL: c.Name + " DESC"} }

// BoolCol 是布尔列（SQLite 以 0/1 存储）。
type BoolCol struct{ Name string }

func (c BoolCol) Eq(v bool) Expr {
	n := 0
	if v {
		n = 1
	}
	return Expr{SQL: c.Name + " = ?", Args: []any{n}}
}
func (c BoolCol) IsNull() Expr    { return Expr{SQL: c.Name + " IS NULL"} }
func (c BoolCol) IsNotNull() Expr { return Expr{SQL: c.Name + " IS NOT NULL"} }
func (c BoolCol) Asc() Order      { return Order{SQL: c.Name + " ASC"} }
func (c BoolCol) Desc() Order     { return Order{SQL: c.Name + " DESC"} }

// BytesCol 是二进制列。
type BytesCol struct{ Name string }

func (c BytesCol) Eq(v []byte) Expr {
	return Expr{SQL: c.Name + " = ?", Args: []any{v}}
}
func (c BytesCol) IsNull() Expr    { return Expr{SQL: c.Name + " IS NULL"} }
func (c BytesCol) IsNotNull() Expr { return Expr{SQL: c.Name + " IS NOT NULL"} }

// LimitClause 返回 " LIMIT ? OFFSET ?" 或 " LIMIT ?"；limit<=0 时不限制。
func LimitClause(limit, offset int) (string, []any) {
	if limit <= 0 {
		return "", nil
	}
	if offset > 0 {
		return " LIMIT ? OFFSET ?", []any{limit, offset}
	}
	return " LIMIT ?", []any{limit}
}

var _ = fmt.Sprint

// ErrNoRows 是查询无结果的哨兵错误，与 sql.ErrNoRows 等价。
var ErrNoRows = sql.ErrNoRows

// ErrNoCondition 表示条件删除缺少 WHERE，为避免全表误删直接拒绝。
var ErrNoCondition = errors.New("prism/db: delete requires at least one where condition")
