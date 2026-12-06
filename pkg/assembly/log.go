package assembly

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"time"
)

// LogOptions 控制默认日志格式。
type LogOptions struct {
	Level slog.Level
	Color bool // 由 NewLogger 自动探测，也可显式覆盖
	Out   io.Writer
}

// NewLogger 返回统一风格的彩色日志：一行一条，字段固定顺序。
func NewLogger(o LogOptions) *slog.Logger {
	out := o.Out
	if out == nil {
		out = os.Stdout
	}
	color := o.Color
	if os.Getenv("NO_COLOR") != "" {
		color = false
	} else if f, ok := out.(*os.File); ok {
		if st, err := f.Stat(); err == nil {
			color = st.Mode()&os.ModeCharDevice != 0
		}
	}
	return slog.New(&lineHandler{out: out, level: o.Level, color: color})
}

type lineHandler struct {
	out   io.Writer
	level slog.Level
	color bool
	attrs []slog.Attr
	mu    sync.Mutex
}

func (h *lineHandler) Enabled(_ context.Context, l slog.Level) bool { return l >= h.level }

func (h *lineHandler) WithAttrs(as []slog.Attr) slog.Handler {
	return &lineHandler{
		out:   h.out,
		level: h.level,
		color: h.color,
		attrs: append(append([]slog.Attr(nil), h.attrs...), as...),
	}
}

func (h *lineHandler) WithGroup(string) slog.Handler { return h }

const (
	ansiReset  = "\x1b[0m"
	ansiDim    = "\x1b[2m"
	ansiBold   = "\x1b[1m"
	ansiRed    = "\x1b[31m"
	ansiGreen  = "\x1b[32m"
	ansiYellow = "\x1b[33m"
	ansiCyan   = "\x1b[36m"
	ansiGray   = "\x1b[90m"
)

func (h *lineHandler) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	ts := r.Time.Format("15:04:05.000")

	level, lc := "INFO", ansiGreen
	switch {
	case r.Level >= slog.LevelError:
		level, lc = "ERRO", ansiRed
	case r.Level >= slog.LevelWarn:
		level, lc = "WARN", ansiYellow
	case r.Level >= slog.LevelInfo:
		level, lc = "INFO", ansiGreen
	default:
		level, lc = "DEBU", ansiCyan
	}
	level = fmt.Sprintf("%-4s", level)

	if h.color {
		b.WriteString(ansiDim + ts + ansiReset + " ")
		b.WriteString(lc + ansiBold + level + ansiReset + " ")
		msgColor := ansiBold
		if strings.HasPrefix(r.Message, "♥") {
			msgColor = ansiBold + "\x1b[95m"
		}
		b.WriteString(msgColor + r.Message + ansiReset)
	} else {
		b.WriteString(ts + " " + level + " " + r.Message)
	}

	writeAttr := func(k string, v slog.Value) {
		val := v.Resolve().String()
		if val == "" {
			return
		}
		if h.color {
			b.WriteString(" " + ansiDim + k + "=" + ansiReset + colorValue(val))
		} else {
			b.WriteString(" " + k + "=" + val)
		}
	}
	for _, a := range h.attrs {
		writeAttr(a.Key, a.Value)
	}
	r.Attrs(func(a slog.Attr) bool {
		writeAttr(a.Key, a.Value)
		return true
	})
	b.WriteString("\n")

	h.mu.Lock()
	defer h.mu.Unlock()
	_, err := io.WriteString(h.out, b.String())
	return err
}

// colorValue 给高频字段一点棱镜色：错误红、方向/结果绿。
func colorValue(v string) string {
	switch {
	case v == "sys_err" || strings.Contains(v, "error") || strings.Contains(v, "err="):
		return ansiRed + v + ansiReset
	case v == "ok":
		return ansiGreen + v + ansiReset
	case strings.HasPrefix(v, "0x"):
		return ansiCyan + v + ansiReset
	}
	return v
}

var _ = time.Now
