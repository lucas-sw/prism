// Package log 是 prism 的日志内核：数据构建（Builder）与打印（Sink）分离。
//
// 业务侧只描述「发生了什么」，不关心落到哪里：
//
//	infra.Log().Ctx(ctx).Info("report received").
//		Str("device", mac).Dur(time.Since(start)).Send()
//
// 打印由 Sink 决定，默认是带颜色的终端文本；用户实现 Sink 即可接到文件、
// 远程采集或既有日志系统。内置 JSON Sink 与 slog 适配器。
package log

import (
	"context"
	"os"
	"runtime"
	"strconv"
	"time"

	"github.com/lucas-sw/prism/pkg/trace"
)

// Sink 是日志落地端。实现它即可自定义输出位置与格式。
type Sink interface {
	// Write 接收一条已构建好的日志；实现方需要自行保证并发安全。
	Write(Record)
}

// SinkFunc 让普通函数满足 Sink。
type SinkFunc func(Record)

// Write 实现 Sink。
func (f SinkFunc) Write(r Record) { f(r) }

// Option 调整 Logger。
type Option func(*Logger)

// WithSink 指定落地端（默认终端彩色文本）。
func WithSink(s Sink) Option { return func(l *Logger) { l.sink = s } }

// WithLevel 设置最低输出级别。
func WithLevel(lv Level) Option { return func(l *Logger) { l.min = lv } }

// WithGroup 设置日志分组（默认等于服务名）。
func WithGroup(g string) Option { return func(l *Logger) { l.group = g } }

// WithModule 设置子模块名（如 db / cache / session）。
func WithModule(m string) Option { return func(l *Logger) { l.module = m } }

// WithCaller 控制是否记录调用点。
func WithCaller(on bool) Option { return func(l *Logger) { l.caller = on } }

// WithFields 附加固定字段（每条日志都会带上）。
func WithFields(fs ...Field) Option { return func(l *Logger) { l.fields = append(l.fields, fs...) } }

// ContextFunc 从上下文里提取字段；返回值会追加到每条日志。
//
// 典型用法：把 user_id / tenant / device 之类由中间件放进 ctx 的信息
// 自动带进日志，业务无需每处手动写。
type ContextFunc func(context.Context) []Field

// WithContextInjector 注册上下文注入器：Ctx(ctx) 时自动展开成字段。
func WithContextInjector(fn ContextFunc) Option {
	return func(l *Logger) { l.ctxFn = fn }
}

// withClock 便于测试。
func withClock(now func() time.Time) Option { return func(l *Logger) { l.now = now } }

// Logger 绑定到「一个服务 + 一个分组」，可安全并发使用。
type Logger struct {
	service string
	group   string
	module  string
	min     Level
	sink    Sink
	caller  bool
	fields  []Field
	traceID string
	ctxFn   ContextFunc
	now     func() time.Time
}

// New 创建日志器。service 会写进每条记录，方便多服务共用一个输出端时区分。
func New(service string, opts ...Option) *Logger {
	l := &Logger{
		service: service,
		group:   service,
		min:     Info,
		sink:    NewTextSink(os.Stderr, TextOptions{Color: ColorAuto}),
		caller:  true,
		now:     time.Now,
	}
	for _, o := range opts {
		o(l)
	}
	return l
}

// Service 返回日志器绑定的服务名。
func (l *Logger) Service() string { return l.service }

// Group 返回日志分组。
func (l *Logger) Group() string { return l.group }

// Sink 返回当前落地端。
func (l *Logger) Sink() Sink { return l.sink }

// Named 返回带子模块名的副本（共享 Sink 与级别）。
func (l *Logger) Named(module string) *Logger {
	cp := *l
	cp.module = module
	return &cp
}

// With 返回追加固定字段的副本。
func (l *Logger) With(fs ...Field) *Logger {
	cp := *l
	cp.fields = append(append([]Field{}, l.fields...), fs...)
	return &cp
}

// Enabled 报告某级别是否会被输出。
func (l *Logger) Enabled(lv Level) bool { return lv >= l.min }

// Ctx 返回绑定上下文 trace id 的副本。
//
//	infra.Log().Ctx(ctx).Info("report received").Str("device", mac).Send()
func (l *Logger) Ctx(ctx context.Context) *Logger {
	cp := *l
	cp.traceID = trace.From(ctx)
	if l.ctxFn != nil {
		if extra := l.ctxFn(ctx); len(extra) > 0 {
			cp.fields = append(append([]Field{}, cp.fields...), extra...)
		}
	}
	return &cp
}

// At 以指定级别开始一条空消息日志（供中间件 / Hook 使用）。
func (l *Logger) At(lv Level) *Builder { return l.newBuilder(lv, "") }

// Debug 构建一条 debug 日志。
func (l *Logger) Debug(msg string) *Builder { return l.newBuilder(Debug, msg) }

// Info 构建一条 info 日志。
func (l *Logger) Info(msg string) *Builder { return l.newBuilder(Info, msg) }

// Warn 构建一条 warn 日志。
func (l *Logger) Warn(msg string) *Builder { return l.newBuilder(Warn, msg) }

// Error 构建一条 error 日志。
func (l *Logger) Error(msg string) *Builder { return l.newBuilder(Error, msg) }

// Fatal 构建一条 fatal 日志；Send 后退出进程。
func (l *Logger) Fatal(msg string) *Builder { return l.newBuilder(Fatal, msg) }

func (l *Logger) newBuilder(lv Level, msg string) *Builder {
	return &Builder{l: l, rec: Record{Level: lv, Message: msg, TraceID: l.traceID}}
}

// Log 是一次性写入的便捷入口。
func (l *Logger) Log(ctx context.Context, lv Level, msg string, fs ...Field) {
	b := l.Ctx(ctx).newBuilder(lv, msg)
	b.Fields(fs...).Send()
}

// Builder 收集一条日志的全部数据，Send 时一次性提交给 Sink。
type Builder struct {
	l   *Logger
	rec Record
}

func (b *Builder) withLevel(lv Level) *Builder     { b.rec.Level = lv; return b }
func (b *Builder) withMessage(msg string) *Builder { b.rec.Message = msg; return b }

// Str 追加字符串字段。
func (b *Builder) Str(k, v string) *Builder { return b.Any(k, v) }

// Int 追加整数字段。
func (b *Builder) Int(k string, v int) *Builder { return b.Any(k, v) }

// Int64 追加 int64 字段。
func (b *Builder) Int64(k string, v int64) *Builder { return b.Any(k, v) }

// Uint64 追加 uint64 字段。
func (b *Builder) Uint64(k string, v uint64) *Builder { return b.Any(k, v) }

// Bool 追加布尔字段。
func (b *Builder) Bool(k string, v bool) *Builder { return b.Any(k, v) }

// Float64 追加浮点字段。
func (b *Builder) Float64(k string, v float64) *Builder { return b.Any(k, v) }

// Any 追加任意类型字段。
func (b *Builder) Any(k string, v any) *Builder {
	b.rec.Fields = append(b.rec.Fields, Field{Key: k, Value: v})
	return b
}

// Fields 批量追加字段。
func (b *Builder) Fields(fs ...Field) *Builder {
	b.rec.Fields = append(b.rec.Fields, fs...)
	return b
}

// Trace 显式指定 trace id（默认从 Ctx 取）。
func (b *Builder) Trace(id string) *Builder { b.rec.TraceID = id; return b }

// Dur 记录耗时；同时写入 dur 字段。
func (b *Builder) Dur(d time.Duration) *Builder {
	b.rec.Duration = d
	return b
}

// Err 记录错误。
func (b *Builder) Err(err error) *Builder { b.rec.Err = err; return b }

// Stack 记录堆栈文本。
func (b *Builder) Stack(s string) *Builder { b.rec.Stack = s; return b }

// Msg 覆盖消息文本（供 At 起的构建器补消息）。
func (b *Builder) Msg(msg string) *Builder { b.rec.Message = msg; return b }

// Level 覆盖级别（用于细粒度过滤）。
func (b *Builder) Level(lv Level) *Builder { b.rec.Level = lv; return b }

// exitFunc 便于测试 Fatal 行为。
var exitFunc = os.Exit

// Send 提交日志。级别低于阈值时直接丢弃。
func (b *Builder) Send() {
	if b == nil || b.l == nil {
		return
	}
	l := b.l
	rec := b.rec
	if rec.Level < l.min {
		return
	}
	rec.Time = l.now()
	if rec.Service == "" {
		rec.Service = l.service
	}
	if rec.Group == "" {
		rec.Group = l.group
	}
	if rec.Module == "" {
		rec.Module = l.module
	}
	if rec.Caller == "" && l.caller {
		rec.Caller = callerOf(2)
	}
	if len(l.fields) > 0 {
		rec.Fields = append(append([]Field{}, l.fields...), rec.Fields...)
	}
	l.sink.Write(rec)
	if rec.Level == Fatal {
		exitFunc(1)
	}
}

// callerOf 返回调用点 file:line。
func callerOf(skip int) string {
	_, file, line, ok := runtime.Caller(skip)
	if !ok {
		return ""
	}
	for i := len(file) - 1; i >= 0; i-- {
		if file[i] == '/' {
			file = file[i+1:]
			break
		}
	}
	return file + ":" + strconv.Itoa(line)
}

// 字段构造器，便于把字段与业务逻辑解耦（如中间件统一拼 fields）。

// Str 构造字符串字段。
func Str(k, v string) Field { return Field{Key: k, Value: v} }

// Int 构造整数字段。
func Int(k string, v int) Field { return Field{Key: k, Value: v} }

// Int64 构造 int64 字段。
func Int64(k string, v int64) Field { return Field{Key: k, Value: v} }

// Uint64 构造 uint64 字段。
func Uint64(k string, v uint64) Field { return Field{Key: k, Value: v} }

// Bool 构造布尔字段。
func Bool(k string, v bool) Field { return Field{Key: k, Value: v} }

// Float64 构造浮点字段。
func Float64(k string, v float64) Field { return Field{Key: k, Value: v} }

// Any 构造任意类型字段。
func Any(k string, v any) Field { return Field{Key: k, Value: v} }

// Err 构造错误字段。
func Err(err error) Field { return Field{Key: "err", Value: err} }

// Dur 构造耗时字段。
func Dur(d time.Duration) Field { return Field{Key: "dur", Value: d} }
