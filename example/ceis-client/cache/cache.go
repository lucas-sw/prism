package cache

import (
	pkgcache "github.com/lucas-sw/prism/pkg/cache"
)

// Store 是业务缓存层，底层由框架注入高性能 KV。
// 用户可在此目录下自由扩展文件与强类型方法。
type Store struct {
	KV *pkgcache.Store
}

func New(kv *pkgcache.Store) *Store {
	return &Store{KV: kv}
}
