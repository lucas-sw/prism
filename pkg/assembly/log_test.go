package assembly

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

func TestLoggerTextFormat(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelDebug, Out: &buf})
	log.Info("frame", "dir", "in", "cmd", "0x03", "outcome", "ok")

	out := buf.String()
	for _, want := range []string{"level=INFO", "msg=frame", "dir=in", "cmd=0x03", "outcome=ok", "time="} {
		if !strings.Contains(out, want) {
			t.Fatalf("标准 slog 文本格式缺少 %q: %s", want, out)
		}
	}
	if strings.Contains(out, "\x1b[") {
		t.Fatalf("不应再输出 ANSI 颜色: %q", out)
	}
}

func TestLoggerLevelFilter(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelWarn, Out: &buf})
	log.Info("hidden")
	log.Warn("shown")
	out := buf.String()
	if strings.Contains(out, "hidden") {
		t.Fatalf("低于级别不应输出: %s", out)
	}
	if !strings.Contains(out, "shown") {
		t.Fatalf("应输出 WARN: %s", out)
	}
}

func TestLoggerDefaultsToStdout(t *testing.T) {
	log := NewLogger(LogOptions{})
	if log == nil {
		t.Fatal("NewLogger 不应返回 nil")
	}
}
