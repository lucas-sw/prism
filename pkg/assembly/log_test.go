package assembly

import (
	"bytes"
	"log/slog"
	"os"
	"strings"
	"testing"
)

func TestLoggerColorAndFields(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelDebug, Color: true, Out: &buf})
	log.Info("frame", "dir", "in", "cmd", "0x03", "outcome", "ok")
	out := buf.String()
	if !strings.Contains(out, "\x1b[") || !strings.Contains(out, "INFO") || !strings.Contains(out, "cmd=") || !strings.Contains(out, "0x03") {
		t.Fatalf("colored output = %q", out)
	}

	buf.Reset()
	log.Debug("dbg")
	if !strings.Contains(buf.String(), "DEBU") {
		t.Fatal("debug level should pass")
	}
}

func TestLoggerNoColorWithEnv(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Out: &buf, Color: true})
	log.Warn("w")
	if strings.Contains(buf.String(), "\x1b[") {
		t.Fatal("NO_COLOR should disable ansi")
	}
}

func TestLoggerLevelFilter(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Level: slog.LevelWarn, Out: &buf})
	log.Info("hidden")
	if buf.Len() != 0 {
		t.Fatal("info should be filtered")
	}
	log.Error("shown")
	if !strings.Contains(buf.String(), "ERRO") {
		t.Fatal("error should pass")
	}
}

func TestLoggerWithAttrs(t *testing.T) {
	var buf bytes.Buffer
	log := NewLogger(LogOptions{Out: &buf}).With("app", "x")
	log.Info("m", "k", "v")
	if !strings.Contains(buf.String(), "app=x") || !strings.Contains(buf.String(), "k=v") {
		t.Fatalf("attrs = %q", buf.String())
	}
}

func TestLoggerFileDefaults(t *testing.T) {
	log := NewLogger(LogOptions{Level: slog.LevelInfo})
	if log == nil {
		t.Fatal("nil logger")
	}
	_ = os.Stdout
}
