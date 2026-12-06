package db

import (
	"context"

	pkgdb "github.com/lucas-sw/prism/pkg/db"
)

// Store 是业务数据访问层，聚合 ddl/*.sql 生成的强类型 Repo 与底层 SQLite 引擎。
// 用户可在此目录下自由扩展文件与自定义复杂 SQL。
type Store struct {
	DB *pkgdb.DB
	*Repos
}

// New 构造数据访问层。
func New(raw *pkgdb.DB) *Store {
	return &Store{DB: raw, Repos: newRepos(raw)}
}

// Tx 在单个事务中执行业务操作，返回错误或 panic 时自动回滚。
func (s *Store) Tx(ctx context.Context, fn func(tx *Store) error) error {
	return s.DB.Tx(ctx, func(tx *pkgdb.Tx) error {
		return fn(&Store{DB: s.DB, Repos: newRepos(tx)})
	})
}

// Close 关闭底层连接池。
func (s *Store) Close() error {
	return s.DB.Close()
}
