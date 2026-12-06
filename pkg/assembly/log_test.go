package assembly

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
)

func TestLoggerJSONFormat(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelDebug, Out: &buf})
	log.Info("frame", "dir", "in", "cmd", "0x03", "outcome", "ok")

	out := strings.TrimSpace(buf.String())
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("输出不是合法 JSON: %v\n%s", err, out)
	}
	if got["level"] != "INFO" || got["msg"] != "frame" {
		t.Fatalf("基础字段不符: %v", got)
	}
	if got["dir"] != "in" || got["cmd"] != "0x03" || got["outcome"] != "ok" {
		t.Fatalf("业务字段不符: %v", got)
	}
	if _, ok := got["time"]; !ok {
		t.Fatal("缺少 time 字段")
	}
	if strings.Contains(out, "level=") {
		t.Fatalf("不应再输出 key=value 文本格式: %q", out)
	}
}

func TestLoggerLevelFilter(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelWarn, Out: &buf})
	log.Info("hidden")
	log.Warn("shown")
	out := buf.String()
	if strings.Contains(out, `"msg":"hidden"`) {
		t.Fatalf("低于级别不应输出: %s", out)
	}
	if !strings.Contains(out, `"level":"WARN"`) {
		t.Fatalf("应输出 WARN: %s", out)
	}
}

func TestLoggerDefaultsToStdout(t *testing.T) {
	log := NewLogger(LogOptions{})
	if log == nil {
		t.Fatal("NewLogger 不应返回 nil")
	}
}
