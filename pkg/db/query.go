package db

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
)

// Query 是一个极小的查询构造器：只拼 WHERE / ORDER / LIMIT，
// 不解析 SQL、不做反射。由生成的 model 包驱动。
type Query struct {
	table  string
	cols   string
	exprs  []Expr
	orders []Order
	limit  int
	offset int
}

// NewQuery 构造一次查询：table 是表名，cols 是 SELECT 的列清单。
func NewQuery(table, cols string) *Query {
	if cols == "" {
		cols = "*"
	}
	return &Query{table: table, cols: cols}
}

// Where 追加条件（AND 连接）。
func (q *Query) Where(exprs ...Expr) *Query {
	q.exprs = append(q.exprs, exprs...)
	return q
}

// Order 追加排序。
func (q *Query) Order(orders ...Order) *Query {
	q.orders = append(q.orders, orders...)
	return q
}

// Orders 返回已追加的排序（没有时为空，由调用方决定默认排序）。
func (q *Query) Orders() []Order { return q.orders }

// Limit 设置条数与偏移；n <= 0 表示不限。
func (q *Query) Limit(n, offset int) *Query {
	q.limit, q.offset = n, offset
	return q
}

// SQL 返回带占位符的完整语句与其参数。
func (q *Query) SQL() (string, []any) {
	var b strings.Builder
	b.WriteString("SELECT ")
	b.WriteString(q.cols)
	b.WriteString(" FROM ")
	b.WriteString(q.table)
	where, args := WhereClause(q.exprs)
	b.WriteString(where)
	if o := OrderClause(q.orders); o != "" {
		b.WriteString(" ")
		b.WriteString(o)
	}
	if q.limit > 0 {
		b.WriteString(fmt.Sprintf(" LIMIT %d OFFSET %d", q.limit, maxInt(q.offset, 0)))
	}
	return b.String(), args
}

// CountSQL 返回同条件的 COUNT 语句与其参数。
func (q *Query) CountSQL() (string, []any) {
	where, args := WhereClause(q.exprs)
	return "SELECT COUNT(*) FROM " + q.table + where, args
}

// Find 执行查询：先 COUNT，再取当前页，每行交给 scan。
func Find[T any](q *Query, scan func(*sql.Rows) (*T, error)) ([]*T, int64, error) {
	return FindContext(context.Background(), q, scan)
}

// FindContext 是 Find 的带 ctx 版本。
func FindContext[T any](ctx context.Context, q *Query, scan func(*sql.Rows) (*T, error)) ([]*T, int64, error) {
	store := FromContext(ctx)
	if store == nil {
		return nil, 0, fmt.Errorf("prism/db: no db in context")
	}
	countSQL, countArgs := q.CountSQL()
	var total int64
	if err := store.QueryRowContext(ctx, countSQL, countArgs...).Scan(&total); err != nil {
		return nil, 0, err
	}
	query, args := q.SQL()
	rows, err := store.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	var out []*T
	for rows.Next() {
		item, err := scan(rows)
		if err != nil {
			return nil, 0, err
		}
		out = append(out, item)
	}
	return out, total, rows.Err()
}

// ctxKey 是 DB 挂在 context 上的键。
type ctxKey struct{}

// WithContext 把 *DB 注入 context（供 Query 使用）。
func WithContext(ctx context.Context, d *DB) context.Context {
	return context.WithValue(ctx, ctxKey{}, d)
}

// FromContext 取出注入的 *DB；没有时返回 nil。
func FromContext(ctx context.Context) *DB {
	if ctx == nil {
		return nil
	}
	d, _ := ctx.Value(ctxKey{}).(*DB)
	return d
}

// maxInt 返回较大值。
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
