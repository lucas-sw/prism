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
