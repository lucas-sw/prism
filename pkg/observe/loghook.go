package observe

import (
	"time"

	"github.com/lucas-sw/prism/pkg/log"
)

// LogOptions 调整日志 Hook 的行为。
type LogOptions struct {
	// Slow 是全局慢操作阈值；0 表示只信 Op.Slow。
	Slow time.Duration
	// Skip 可按组件过滤（返回 true 表示不记）。
	Skip func(Op) bool
}

// LogHook 把观测数据写成结构化日志：
//
//	出错         → ERROR
//	超过慢阈值   → WARN
//	其余         → Op.Level（通常是 DEBUG/INFO）
//
// 每条日志都带 component / op / dur，有 trace 时自动带 trace_id。
func LogHook(l *log.Logger, opt LogOptions) Hook {
	if l == nil {
		return HookFunc(func(Op) {})
	}
	return HookFunc(func(op Op) {
		if opt.Skip != nil && opt.Skip(op) {
			return
		}
		level := op.Level
		if level < log.Debug {
			level = log.Debug
		}
		slow := op.Slow
		if slow == 0 {
			slow = opt.Slow
		}
		if slow > 0 && op.Duration >= slow {
			if level < log.Warn {
				level = log.Warn
			}
		}
		if op.Err != nil {
			level = log.Error
		}

		b := l.At(level).
			Str("component", op.Component).
			Str("op", op.Name)
		if op.TraceID != "" {
			b = b.Trace(op.TraceID)
		}
		if op.Duration > 0 {
			b = b.Dur(op.Duration)
		}
		for _, f := range op.Fields {
			b = b.Fields(f)
		}
		if op.Err != nil {
			b = b.Err(op.Err)
		}
		b.Send()
	})
}
