package assembly

// 本文件是 Runtime 的日志构造。

import (
	"io"
	"log/slog"
	"os"
)

func newDefaultLogger(level string) *slog.Logger {
	return newJSONLogger(os.Stdout, level)
}

// newJSONLogger 是默认日志的实际构造，抽出来便于测试捕获输出。
func newJSONLogger(w io.Writer, level string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: parseLevel(level)}))
}

func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

// reconnectLoop 在连接断开后按退避重拨；成功后回调业务重新登录。
