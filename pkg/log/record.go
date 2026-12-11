package log

import (
	"fmt"
	"time"
)

// Level 是日志级别。
type Level int8

const (
	// Debug 用于开发期的细节。
	Debug Level = iota
	// Info 是默认级别。
	Info
	// Warn 表示可恢复的异常。
	Warn
	// Error 表示请求失败但进程可继续。
	Error
	// Fatal 记录后退出进程。
	Fatal
)

// String 返回级别的短名。
func (l Level) String() string {
	switch l {
	case Debug:
		return "DEBUG"
	case Info:
		return "INFO"
	case Warn:
		return "WARN"
	case Error:
		return "ERROR"
	case Fatal:
		return "FATAL"
	}
	return fmt.Sprintf("LEVEL(%d)", int8(l))
}

// ParseLevel 解析级别名（大小写不敏感）；空串按 info 处理。
func ParseLevel(s string) (Level, error) {
	switch s {
	case "", "info", "INFO", "Info":
		return Info, nil
	case "debug", "DEBUG", "Debug":
		return Debug, nil
	case "warn", "WARN", "Warn", "warning", "WARNING":
		return Warn, nil
	case "error", "ERROR", "Error", "err", "ERR":
		return Error, nil
	case "fatal", "FATAL", "Fatal":
		return Fatal, nil
	}
	return Info, fmt.Errorf("log: 未知级别 %q -> 可用 debug/info/warn/error/fatal", s)
}

// Field 是一条结构化字段。值可以是任意类型，由 Sink 决定如何序列化。
type Field struct {
	Key   string
	Value any
}

// Record 是提交给 Sink 的完整日志数据。
//
// 这是「数据」与「打印」的分界线：Builder 负责填充它，Sink 负责渲染它。
// 用户自定义 Sink 时只需要读这个结构，不需要理解格式化细节。
type Record struct {
	Time     time.Time
	Level    Level
	Service  string // 服务名，如 dev_server
	Group    string // 日志分组，默认等于服务名
	Module   string // 子模块，如 db / cache / session
	TraceID  string // 请求级追踪 id，可为空
	Caller   string // 调用点 file:line
	Message  string
	Fields   []Field
	Err      error
	Duration time.Duration // 耗时（可选，0 表示未设置）
	Stack    string        // 错误堆栈（Fatal 或显式开启）
}

// Get 返回某字段的值。
func (r Record) Get(key string) (any, bool) {
	for _, f := range r.Fields {
		if f.Key == key {
			return f.Value, true
		}
	}
	return nil, false
}

// Attrs 返回字段的扁平副本，供 Sink 遍历。
func (r Record) Attrs() []Field { return r.Fields }
