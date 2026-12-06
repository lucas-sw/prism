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
	h := &slogHook{log: NewLogger(LogOptions{Out: &buf, Color: false})}
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Dur: time.Millisecond})
	h.OnFrame(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D1", Err: errBoom})
	out := buf.String()
	if !strings.Contains(out, "frame") || !strings.Contains(out, "outcome=sys_err") {
		t.Fatalf("hook output = %q", out)
	}
}

func TestSlogHookPulse(t *testing.T) {
	var buf bytes.Buffer
	h := &slogHook{
		log:      NewLogger(LogOptions{Out: &buf, Color: false}),
		periodic: map[uint32]time.Duration{0x03: 5 * time.Second},
		oneway:   map[uint32]bool{},
	}
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	h.OnFrame(interaction.Event{Cmd: 0x03, Dir: "in", ClientID: "D1"})
	out := buf.String()
	if !strings.Contains(out, "pulse") || !strings.Contains(out, "beat=") || !strings.Contains(out, "bpm=") {
		t.Fatalf("pulse output = %q", out)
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
