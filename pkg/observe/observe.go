// Package observe 是 prism 的观测总线：组件只上报「发生了什么」，
// 落地方式（日志 / 指标 / 链路）由 Hook 决定。
//
// 组件侧用法（db / cache / proxy 内部已接好）：
//
//	observe.Do(ctx, observe.Op{Component: "cache", Name: "get"}, func() error { ... })
//
// 框架侧用法（assembly 启动时注册一次）：
//
//	unregister := observe.Register(observe.LogHook(logger))
//	defer unregister()
package observe

import (
	"context"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/trace"
)

// Op 是一次可观测操作的描述。
type Op struct {
	// Component 是组件名：db / cache / proxy / session / ...
	Component string
	// Name 是操作名：query / get / set / oss_fetch / ...
	Name string
	// TraceID 自动从 ctx 提取，一般不用手动填。
	TraceID string
	// Duration、Err 由 Do 自动填充。
	Duration time.Duration
	Err      error
	// Level 是「正常情况」下的建议级别；出错或变慢会升级。
	Level log.Level
	// Slow 是慢操作阈值：Duration 超过它升级为 Warn。
	Slow time.Duration
	// Fields 是附加信息（key、sql、命中与否等）。
	Fields []log.Field
}

// Hook 接收观测数据。实现方需要自行保证并发安全。
type Hook interface {
	Observe(Op)
}

// HookFunc 让普通函数满足 Hook。
type HookFunc func(Op)

// Observe 实现 Hook。
func (f HookFunc) Observe(op Op) { f(op) }

type entry struct {
	id   uint64
	hook Hook
}

var (
	mu    sync.RWMutex
	hooks []entry
	seq   uint64
)

// Register 注册一个 Hook，返回注销函数（幂等）。
//
// 内部按自增 id 管理，不对 Hook 做相等比较：函数类型的 Hook 不可比较，
// 用 == 会 panic。
func Register(h Hook) func() {
	if h == nil {
		return func() {}
	}
	mu.Lock()
	seq++
	id := seq
	hooks = append(hooks, entry{id: id, hook: h})
	mu.Unlock()

	removed := false
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if removed {
			return
		}
		removed = true
		for i, cur := range hooks {
			if cur.id == id {
				hooks = append(hooks[:i], hooks[i+1:]...)
				return
			}
		}
	}
}

// Active 报告当前是否注册了 Hook。
//
// 组件用它做「零成本短路」：没有采集端时不必构造 Op、字段与时间戳。
func Active() bool {
	mu.RLock()
	defer mu.RUnlock()
	return len(hooks) > 0
}

// Emit 把操作广播给全部 Hook；没有注册时是空操作。
func Emit(op Op) {
	if op.TraceID == "" {
		op.TraceID = ""
	}
	mu.RLock()
	cur := make([]Hook, 0, len(hooks))
	for _, e := range hooks {
		cur = append(cur, e.hook)
	}
	mu.RUnlock()
	for _, h := range cur {
		h.Observe(op)
	}
}

// Do 执行 fn 并上报一次操作：自动计时、捕错、带 trace id。
//
// fn 返回的错误原样返回，不改变业务行为——观测永远不干扰主流程。
func Do(ctx context.Context, op Op, fn func() error) error {
	if op.TraceID == "" {
		op.TraceID = trace.From(ctx)
	}
	start := time.Now()
	err := fn()
	op.Duration = time.Since(start)
	if err != nil && op.Err == nil {
		op.Err = err
	}
	Emit(op)
	return err
}

// DoValue 是带返回值的版本。
func DoValue[T any](ctx context.Context, op Op, fn func() (T, error)) (T, error) {
	if op.TraceID == "" {
		op.TraceID = trace.From(ctx)
	}
	start := time.Now()
	v, err := fn()
	op.Duration = time.Since(start)
	if err != nil && op.Err == nil {
		op.Err = err
	}
	Emit(op)
	return v, err
}
