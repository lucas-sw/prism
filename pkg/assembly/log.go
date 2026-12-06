package assembly

import (
	"io"
	"log/slog"
	"os"
)

// LogOptions 控制默认日志输出。
type LogOptions struct {
	Level slog.Level
	Out   io.Writer
}

// NewLogger 返回标准 slog 文本日志：time/level/msg + 结构化字段。
//
// 不再自绘格式，直接使用 slog.TextHandler，便于与日志采集链路对接。
func NewLogger(o LogOptions) *slog.Logger {
	out := o.Out
	if out == nil {
		out = os.Stdout
	}
	return slog.New(slog.NewTextHandler(out, &slog.HandlerOptions{Level: o.Level}))
}
