package httpproxy

import (
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/fetch"
	"github.com/lucas-sw/prism/pkg/httpproxy/internal/observe"
	"github.com/lucas-sw/prism/pkg/log"
)

// Observer 接收代理的运行事件；用户可实现它接入自己的日志/指标系统。
type Observer = observe.Observer

// RequestEvent 是一次客户端请求。
type RequestEvent = observe.RequestEvent

// FetchEvent 是一次回源尝试。
type FetchEvent = observe.FetchEvent

// StateEvent 是状态迁移。
type StateEvent = observe.StateEvent

// Noop 是默认实现。
type Noop = observe.Noop

// 上游错误，供调用方判断。
var (
	ErrNotFound  = fetch.ErrNotFound
	ErrForbidden = fetch.ErrForbidden
	ErrTransient = fetch.ErrTransient
)

// logObserver 把事件写成结构化日志。
type logObserver struct{ l *log.Logger }

// newLogObserver 创建日志观测器。
func newLogObserver(service string) *logObserver {
	return &logObserver{l: log.New(service, log.WithLevel(log.Info))}
}

// Request 实现 Observer。
func (o *logObserver) Request(ev RequestEvent) {
	b := o.l.At(log.Info).Str("event", "request").Str("key", ev.Key)
	if ev.Range != "" {
		b = b.Str("range", ev.Range)
	}
	if ev.Err != nil {
		b = b.Err(ev.Err)
	}
	b.Int64("bytes", ev.Bytes).Dur(ev.Dur).Send()
}

// Fetch 实现 Observer。
func (o *logObserver) Fetch(ev FetchEvent) {
	b := o.l.At(log.Info).Str("event", "fetch").Str("key", ev.Key).Dur(ev.Dur)
	if ev.Err != nil {
		b = b.Err(ev.Err)
	}
	b.Int("attempt", ev.Attempt).Send()
}

// State 实现 Observer。
func (o *logObserver) State(StateEvent) {}
