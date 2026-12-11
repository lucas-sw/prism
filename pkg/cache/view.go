package cache

import (
	"context"
	"time"

	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/observe"
	"github.com/lucas-sw/prism/pkg/trace"
)

// SlowOp 是缓存操作的慢阈值：超过后观测 Hook 会升级为 WARN。
const SlowOp = 20 * time.Millisecond

// Ctx 返回绑定上下文的视图：读写都会带上 trace id 并上报观测总线。
//
//	c := infra.Cache().Ctx(ctx)   // 每个请求一行
//	if v, ok := c.GetString("lot:" + id); ok { ... }
//
// 原 Store 的方法仍然可用（无 trace），适合启动期或后台任务。
func (s *Store) Ctx(ctx context.Context) *View {
	return &View{s: s, ctx: ctx}
}

// View 是带上下文的缓存视图。
type View struct {
	s   *Store
	ctx context.Context
}

func (v *View) emit(name string, key string, dur time.Duration, hit bool) {
	if !observe.Active() {
		return
	}
	observe.Emit(observe.Op{
		Component: "cache",
		Name:      name,
		TraceID:   trace.From(v.ctx),
		Duration:  dur,
		Level:     log.Debug,
		Slow:      SlowOp,
		Fields:    []log.Field{log.Str("key", key), log.Bool("hit", hit)},
	})
}

// Get 读取按键的值。
func (v *View) Get(key string) ([]byte, bool) {
	start := time.Now()
	val, ok := v.s.Get(key)
	v.emit("get", key, time.Since(start), ok)
	return val, ok
}

// GetString 读取字符串值。
func (v *View) GetString(key string) (string, bool) {
	start := time.Now()
	val, ok := v.s.GetString(key)
	v.emit("get_string", key, time.Since(start), ok)
	return val, ok
}

// Set 写入字节值。
func (v *View) Set(key string, val []byte, ttl ...time.Duration) bool {
	start := time.Now()
	ok := v.s.Set(key, val, ttl...)
	v.emit("set", key, time.Since(start), ok)
	return ok
}

// SetString 写入字符串值。
func (v *View) SetString(key, val string) bool {
	start := time.Now()
	ok := v.s.SetString(key, val)
	v.emit("set_string", key, time.Since(start), ok)
	return ok
}

// SetTTL 写入带过期时间的值。
func (v *View) SetTTL(key string, val []byte, ttl time.Duration) bool {
	start := time.Now()
	ok := v.s.SetTTL(key, val, ttl)
	v.emit("set_ttl", key, time.Since(start), ok)
	return ok
}

// Has 报告键是否存在。
func (v *View) Has(key string) bool {
	start := time.Now()
	ok := v.s.Has(key)
	v.emit("has", key, time.Since(start), ok)
	return ok
}

// Delete 删除键。
func (v *View) Delete(key string) {
	start := time.Now()
	v.s.Delete(key)
	v.emit("delete", key, time.Since(start), false)
}
