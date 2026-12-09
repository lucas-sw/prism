package interaction

import "context"

// schedulerKey 是调度器在 context 里的键。
type schedulerKey struct{}

// WithScheduler 把调度器注入 context。
//
// 业务在 handler 里通过 SchedulerFrom 取出调度器，即可在运行期
// 调整周期任务的频率（SetInterval）或启停（SetEnabled），
// 无需业务层持有运行时句柄。
func WithScheduler(ctx context.Context, s *Scheduler) context.Context {
	if ctx == nil || s == nil {
		return ctx
	}
	return context.WithValue(ctx, schedulerKey{}, s)
}

// SchedulerFrom 取出注入的调度器；未注入时返回 (nil, false)。
func SchedulerFrom(ctx context.Context) (*Scheduler, bool) {
	if ctx == nil {
		return nil, false
	}
	s, ok := ctx.Value(schedulerKey{}).(*Scheduler)
	return s, ok && s != nil
}

// connKey 是「本次请求来源连接」在 context 里的键。
type connKey struct{}

// WithConn 把本次请求的来源连接注入 context。
//
// 生成的 handler 把 ctx 原样交给业务方法，出站时再由 Session 取回，
// 这样业务只需要一个标准 context.Context，不必再传 reqctx。
func WithConn(ctx context.Context, c Conn) context.Context {
	if ctx == nil || c == nil {
		return ctx
	}
	return context.WithValue(ctx, connKey{}, c)
}

// From 取出注入的来源连接；没有时返回 nil。
//
// nil 是合法值（ctx 里没有连接），调用方据此回落到本端连接。
func From(ctx context.Context) Conn {
	if ctx == nil {
		return nil
	}
	c, _ := ctx.Value(connKey{}).(Conn)
	return c
}
