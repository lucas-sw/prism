// Package cache 提供克制的高性能内存 KV。
//
// 设计约束：
//   - 只依赖标准库，不启动任何后台协程，生命周期完全由调用方掌握；
//   - key 为 string、value 为 []byte，不使用泛型与 any；
//   - 过期采用「读时惰性删除」，另提供 Prune 主动扫描；
//   - 分片锁降低竞争，key 哈希内联 FNV-1a，零分配。
//
// 本包不知道任何协议、报文或运行时的存在，业务可自由在其上封装。
package cache

import (
	"bytes"
	"sync"
	"time"
)

// 默认参数。
const (
	defaultShards     = 32
	defaultTTL        = 0
	defaultMaxEntries = 0
)

// Option 配置 Store。
type Option func(*options)

type options struct {
	shards     int
	ttl        time.Duration
	maxEntries int
	clock      func() time.Time
}

// WithShards 设置分片数；小于等于 0 时退回默认值，非 2 的幂会向上取整。
func WithShards(n int) Option {
	return func(o *options) {
		if n > 0 {
			o.shards = n
		}
	}
}

// WithTTL 设置默认过期时间；小于等于 0 表示永不过期。
func WithTTL(d time.Duration) Option {
	return func(o *options) { o.ttl = d }
}

// WithMaxEntries 设置最大条目数上限；小于等于 0 表示不限制。
// 上限按分片均摊，单分片写满后写入会被拒绝，避免内存无限增长。
func WithMaxEntries(n int) Option {
	return func(o *options) { o.maxEntries = n }
}

// WithClock 注入时钟，便于测试 TTL。
func WithClock(fn func() time.Time) Option {
	return func(o *options) {
		if fn != nil {
			o.clock = fn
		}
	}
}

type entry struct {
	val      []byte
	expireAt int64 // UnixNano；0 表示永不过期
}

func (e entry) expired(now int64) bool {
	return e.expireAt != 0 && now >= e.expireAt
}

type shard struct {
	mu      sync.RWMutex
	items   map[string]entry
	maxSize int // 0 表示不限制
}

// Store 是分片的内存 KV。
//
// 零值不可用，请通过 New 构造。Store 可安全被多协程并发使用。
type Store struct {
	shards []*shard
	mask   uint64
	ttl    time.Duration
	clock  func() time.Time
}

// New 创建 Store。
func New(opts ...Option) *Store {
	o := options{shards: defaultShards, ttl: defaultTTL, maxEntries: defaultMaxEntries, clock: time.Now}
	for _, fn := range opts {
		fn(&o)
	}

	n := pow2(o.shards)
	perShard := 0
	if o.maxEntries > 0 {
		perShard = o.maxEntries / n
		if perShard < 1 {
			perShard = 1
		}
	}
	shards := make([]*shard, n)
	for i := range shards {
		shards[i] = &shard{items: make(map[string]entry), maxSize: perShard}
	}
	return &Store{shards: shards, mask: uint64(n - 1), ttl: o.ttl, clock: o.clock}
}

// pow2 返回不小于 n 的最小 2 的幂，最少为 1。
func pow2(n int) int {
	if n <= 1 {
		return 1
	}
	p := 1
	for p < n {
		p <<= 1
	}
	return p
}

// fnv1a64 是内联 FNV-1a 哈希，避免额外分配。
func fnv1a64(s string) uint64 {
	const (
		offset64 = 14695981039346656037
		prime64  = 1099511628211
	)
	h := uint64(offset64)
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= prime64
	}
	return h
}

func (s *Store) shardOf(key string) *shard {
	return s.shards[fnv1a64(key)&s.mask]
}

// now 返回纳秒时间戳。
func (s *Store) now() int64 { return s.clock().UnixNano() }

// Set 写入一条数据。
//
// 不传 ttl 时使用默认 TTL；传入 ttl<=0 表示永不过期。
// 返回 false 表示该分片已满且无法腾出空间。
func (s *Store) Set(key string, val []byte, ttl ...time.Duration) bool {
	d := s.ttl
	if len(ttl) > 0 {
		d = ttl[0]
	}
	return s.SetTTL(key, val, d)
}

// SetTTL 以指定 TTL 写入；ttl <= 0 表示永不过期。
// 分片满时先清理过期条目，再淘汰一条旧键。
func (s *Store) SetTTL(key string, val []byte, ttl time.Duration) bool {
	sh := s.shardOf(key)
	now := s.now()

	cp := bytes.Clone(val)
	var expireAt int64
	if ttl > 0 {
		expireAt = now + int64(ttl)
	}
	e := entry{val: cp, expireAt: expireAt}

	sh.mu.Lock()
	defer sh.mu.Unlock()

	// 覆盖已有 key 不受容量限制
	if _, ok := sh.items[key]; ok {
		sh.items[key] = e
		return true
	}
	if sh.maxSize > 0 && len(sh.items) >= sh.maxSize {
		// 先清理本分片已过期条目
		for k, old := range sh.items {
			if old.expired(now) {
				delete(sh.items, k)
			}
		}
		// 仍然满则淘汰一条旧键，保证写入成功且内存不无界增长
		if len(sh.items) >= sh.maxSize {
			for k := range sh.items {
				delete(sh.items, k)
				break
			}
		}
	}
	sh.items[key] = e
	return true
}

// Get 读取副本；不存在或已过期返回 nil, false。
func (s *Store) Get(key string) ([]byte, bool) {
	sh := s.shardOf(key)
	now := s.now()

	sh.mu.RLock()
	e, ok := sh.items[key]
	sh.mu.RUnlock()
	if !ok {
		return nil, false
	}
	if e.expired(now) {
		s.removeIfExpired(key, sh, now)
		return nil, false
	}
	return bytes.Clone(e.val), true
}

// removeIfExpired 在写锁内做二次检查，避免误删并发写入的新值。
func (s *Store) removeIfExpired(key string, sh *shard, now int64) {
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if e, ok := sh.items[key]; ok && e.expired(now) {
		delete(sh.items, key)
	}
}

// Has 报告 key 是否存在且未过期。
func (s *Store) Has(key string) bool {
	_, ok := s.Get(key)
	return ok
}

// SetString 写入字符串。
func (s *Store) SetString(key, val string) bool { return s.Set(key, []byte(val)) }

// GetString 读取字符串。
func (s *Store) GetString(key string) (string, bool) {
	b, ok := s.Get(key)
	if !ok {
		return "", false
	}
	return string(b), true
}

// Delete 删除 key。
func (s *Store) Delete(key string) {
	sh := s.shardOf(key)
	sh.mu.Lock()
	delete(sh.items, key)
	sh.mu.Unlock()
}

// Prune 主动扫描并清理所有已过期条目，返回清理数量。
func (s *Store) Prune() int {
	now := s.now()
	removed := 0
	for _, sh := range s.shards {
		sh.mu.Lock()
		for k, e := range sh.items {
			if e.expired(now) {
				delete(sh.items, k)
				removed++
			}
		}
		sh.mu.Unlock()
	}
	return removed
}

// Clear 清空全部条目。
func (s *Store) Clear() {
	for _, sh := range s.shards {
		sh.mu.Lock()
		sh.items = make(map[string]entry)
		sh.mu.Unlock()
	}
}

// Len 返回当前条目数（包含尚未被惰性清理的过期条目）。
func (s *Store) Len() int {
	now := s.now()
	total := 0
	for _, sh := range s.shards {
		sh.mu.RLock()
		for _, e := range sh.items {
			if !e.expired(now) {
				total++
			}
		}
		sh.mu.RUnlock()
	}
	return total
}

// Cache 是 Store 的别名，语义上表示「一个缓存实例」。
type Cache = Store

// Close 释放缓存占用的内存；可重复调用。
func (s *Store) Close() error {
	s.Clear()
	return nil
}
