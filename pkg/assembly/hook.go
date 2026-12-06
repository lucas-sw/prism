package assembly

import (
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// slogHook 是框架提供的默认日志 Hook：每帧一行结构化日志。
//
// 声明了 periodic 的命令走「脉搏」格式：心跳替代普通 frame 行，
// 额外给出节拍数、间隔、BPM 与抖动。
type slogHook struct {
	log      *slog.Logger
	periodic map[uint32]time.Duration
	oneway   map[uint32]bool

	mu     sync.Mutex
	pulse  map[uint32]*beatTrack
	feedOn bool
}

type beatTrack struct {
	beats     int64
	last      time.Time
	intervals []float64
}

func (h *slogHook) OnFrame(e interaction.Event) {
	// 只有「周期 + 有应答」才按心跳渲染；周期单向仍走普通帧日志。
	if h.periodic != nil && !h.feedOn {
		if period, ok := h.periodic[e.Cmd]; ok && period > 0 && !h.oneway[e.Cmd] {
			h.pulseLine(e, period)
			return
		}
	}
	outcome := "ok"
	errStr := ""
	if e.Err != nil {
		outcome = "sys_err"
		errStr = e.Err.Error()
	}
	h.log.Info("frame",
		"dir", e.Dir,
		"cmd", fmt.Sprintf("0x%02X", e.Cmd),
		"msg_name", e.Msg,
		"client_id", e.ClientID,
		"seq", e.Seq,
		"dur_ms", float64(e.Dur.Microseconds())/1000.0,
		"outcome", outcome,
		"err", errStr,
	)
}

func (h *slogHook) pulseLine(e interaction.Event, period time.Duration) {
	h.mu.Lock()
	if h.pulse == nil {
		h.pulse = map[uint32]*beatTrack{}
	}
	t := h.pulse[e.Cmd]
	if t == nil {
		t = &beatTrack{}
		h.pulse[e.Cmd] = t
	}
	now := time.Now()
	var interval, bpm, jitter float64
	if !t.last.IsZero() {
		interval = float64(now.Sub(t.last).Microseconds()) / 1000
		t.intervals = append(t.intervals, interval)
		if len(t.intervals) > 16 {
			t.intervals = t.intervals[1:]
		}
		if interval > 0 {
			bpm = 60000 / interval
		}
		jitter = stddev(t.intervals)
	}
	t.last = now
	t.beats++
	beats := t.beats
	h.mu.Unlock()

	if bpm == 0 {
		bpm = 60000 / float64(period.Milliseconds())
	}

	// 数值字段直接以数字输出，JSON 日志才能被采集端按数值聚合
	attrs := []any{
		"beat", beats,
		"bpm", round1(bpm),
		"client_id", e.ClientID,
		"dir", e.Dir,
		"cmd", fmt.Sprintf("0x%02X", e.Cmd),
		"dur_ms", float64(e.Dur.Microseconds()) / 1000.0,
	}
	if interval > 0 {
		attrs = append(attrs, "interval_ms", round1(interval))
	}
	if jitter > 0 {
		attrs = append(attrs, "jitter_ms", round1(jitter))
	}
	h.log.Info("♥ pulse", attrs...)
}

// round1 保留一位小数。
func round1(v float64) float64 { return math.Round(v*10) / 10 }

func stddev(xs []float64) float64 {
	if len(xs) < 2 {
		return 0
	}
	var sum float64
	for _, x := range xs {
		sum += x
	}
	avg := sum / float64(len(xs))
	var sq float64
	for _, x := range xs {
		sq += (x - avg) * (x - avg)
	}
	return math.Sqrt(sq / float64(len(xs)))
}

// NewSlogHook 暴露默认日志 Hook，便于业务组合。
// periodic 为空时退化为普通 frame 日志。
func NewSlogHook(log *slog.Logger, periodic map[uint32]time.Duration, oneway map[uint32]bool) interaction.Hook {
	return &slogHook{log: log, periodic: periodic, oneway: oneway}
}

// NewHook 把业务订阅者接到框架默认日志 Hook 前面：
//
//   - inner 非空：事件先给 inner（观测、指标等），再给默认日志 Hook，整体仍是 "info" 级别的一行；
//   - inner 为空且 level != info：只输出 level 级别的 frame 日志，逐帧 pulse 行不输出，避免空转。
//
// 典型用法：配置了 [ui] 时由装配层调用 NewHook(h, log, "info", ...)。
func NewHook(inner interaction.Hook, log *slog.Logger, level string, periodic map[uint32]time.Duration, oneway map[uint32]bool) interaction.Hook {
	if log == nil {
		log = slog.Default()
	}
	base := &slogHook{
		log:      log,
		periodic: periodic,
		oneway:   oneway,
		feedOn:   inner != nil && strings.ToLower(level) != "info",
	}
	if inner == nil {
		return base
	}
	return chainHook{inner: inner, next: base}
}

// chainHook 按序转发帧事件：订阅者在前，日志在后。
type chainHook struct {
	inner interaction.Hook
	next  interaction.Hook
}

func (h chainHook) OnFrame(e interaction.Event) {
	h.inner.OnFrame(e)
	h.next.OnFrame(e)
}
