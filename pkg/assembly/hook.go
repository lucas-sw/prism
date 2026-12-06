package assembly

import (
	"fmt"
	"log/slog"
	"math"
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

	mu    sync.Mutex
	pulse map[uint32]*beatTrack
}

type beatTrack struct {
	beats     int64
	last      time.Time
	intervals []float64
}

func (h *slogHook) OnFrame(e interaction.Event) {
	// 只有「周期 + 有应答」才按心跳渲染；周期单向仍走普通帧日志。
	if h.periodic != nil {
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

	intervalStr, jitterStr := "--", "--"
	if interval > 0 {
		intervalStr = fmt.Sprintf("%.0fms", interval)
	}
	if jitter > 0 {
		jitterStr = fmt.Sprintf("%.1fms", jitter)
	}
	h.log.Info("♥ pulse",
		"beat", beats,
		"interval", intervalStr,
		"bpm", fmt.Sprintf("%.1f", bpm),
		"jitter", jitterStr,
		"client_id", e.ClientID,
		"dir", e.Dir,
		"cmd", fmt.Sprintf("0x%02X", e.Cmd),
		"dur_ms", float64(e.Dur.Microseconds())/1000.0,
	)
}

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
