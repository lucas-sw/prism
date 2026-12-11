// Package observe 定义代理的观测契约。
//
// 只被 L1/L2/L4 使用，自身不依赖任何同工程包。
package observe

import (
	"sync/atomic"
	"time"
)

// Observer 接收代理的运行事件。
type Observer interface {
	Request(RequestEvent)
	Fetch(FetchEvent)
	State(StateEvent)
}

// RequestEvent 是一次客户端请求。
type RequestEvent struct {
	Key     string
	Hit     bool
	Range   string
	Status  int
	Bytes   int64
	TTFB    time.Duration
	Dur     time.Duration
	Err     error
	TraceID string
}

// FetchEvent 是一次回源尝试。
type FetchEvent struct {
	Key     string
	Attempt int
	Status  int
	Bytes   int64
	Dur     time.Duration
	Err     error
}

// StateEvent 是状态迁移（From/To 用 Entry 的状态名，避免反向依赖）。
type StateEvent struct {
	Key  string
	From string
	To   string
}

// Counter 是跨层共享的计数器。
type Counter struct {
	Requests atomic.Int64
	Fetches  atomic.Int64 // 回源次数（用于验证多人复用缓存）
	Failed   atomic.Int64
	Bytes    atomic.Int64
}

// Noop 是默认实现：不产生任何输出。
type Noop struct{}

// Request 实现 Observer。
func (Noop) Request(RequestEvent) {}

// Fetch 实现 Observer。
func (Noop) Fetch(FetchEvent) {}

// State 实现 Observer。
func (Noop) State(StateEvent) {}
