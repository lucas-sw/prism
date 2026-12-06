package assembly

import (
	"bytes"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
)

var errBoom = errors.New("boom")

func TestSlogHookFrame(t *testing.T) {
	var buf bytes.Buffer
	h := &slogHook{log: NewLogger(LogOptions{Out: &buf})}
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Dur: time.Millisecond})
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Err: errBoom})
	out := buf.String()
	if !strings.Contains(out, `"msg":"frame"`) || !strings.Contains(out, `"outcome":"sys_err"`) {
		t.Fatalf("hook output = %q", out)
	}
	if !strings.Contains(out, `"level":"INFO"`) {
		t.Fatalf("应为标准 slog JSON: %q", out)
	}
}

func TestSlogHookPulse(t *testing.T) {
	var buf bytes.Buffer
	h := &slogHook{
		log:      NewLogger(LogOptions{Out: &buf}),
		periodic: map[uint32]time.Duration{0x03: 5 * time.Second},
		oneway:   map[uint32]bool{},
	}
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	out := buf.String()
	for _, want := range []string{`"msg":"♥ pulse"`, `"beat":`, `"bpm":`, `"interval_ms":`} {
		if !strings.Contains(out, want) {
			t.Fatalf("pulse output 缺少 %q: %q", want, out)
		}
	}
	// 数值字段应是数字而不是字符串，便于采集端聚合
	if strings.Contains(out, `"bpm":"`) {
		t.Fatalf("bpm 应为数字: %q", out)
	}
}

func TestStddev(t *testing.T) {
	if stddev(nil) != 0 || stddev([]float64{1}) != 0 {
		t.Fatal("small slices should be 0")
	}
	if got := stddev([]float64{2, 4}); got != 1 {
		t.Fatalf("stddev = %v", got)
	}
}

func TestNewSlogHookNilPeriodic(t *testing.T) {
	h := NewSlogHook(slog.Default(), nil, nil)
	_ = h
}
