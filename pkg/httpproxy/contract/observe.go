package contract

import "time"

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

// StateEvent 是状态迁移。
type StateEvent struct {
	Key  string
	From string
	To   string
}

// Observer 接收代理的运行事件。
type Observer interface {
	Request(RequestEvent)
	Fetch(FetchEvent)
	State(StateEvent)
}

// Noop 是默认实现。
type Noop struct{}

func (Noop) Request(RequestEvent) {}
func (Noop) Fetch(FetchEvent)     {}
func (Noop) State(StateEvent)     {}

// Metrics 是 server / worker 上报计数的最小接口。
type Metrics interface {
	AddRequest()
	AddFetch()
	AddFailed()
	AddBytes(n int64)
}

// NoopMetrics 是不计数实现。
type NoopMetrics struct{}

func (NoopMetrics) AddRequest()    {}
func (NoopMetrics) AddFetch()      {}
func (NoopMetrics) AddFailed()     {}
func (NoopMetrics) AddBytes(int64) {}
