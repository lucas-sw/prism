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

// NewLogger 返回标准 slog JSON 日志：每条一行 JSON，直接可被采集链路解析。
func NewLogger(o LogOptions) *slog.Logger {
	out := o.Out
	if out == nil {
		out = os.Stdout
	}
	return slog.New(slog.NewJSONHandler(out, &slog.HandlerOptions{Level: o.Level}))
}
