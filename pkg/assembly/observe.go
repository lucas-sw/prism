package assembly

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"sort"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	"google.golang.org/protobuf/encoding/protojson"
)

// 观测面（observe）：框架只提供「纯后端」的两块能力，不含任何前端。
//
//   - 本进程内：Subscribe 注册 interaction.Hook 并返回取消函数，收原始帧事件；
//     Run 把协议声明与默认日志 Hook 一起交给外部。
//   - 跨进程：ToObserve 导出一个只读的 HTTP 端点，REST 形态与 prismtt 观测工作台一致：
//     GET /api/state             运行时状态（角色、地址、在线数与设备列表）
//     GET /api/events            最近帧（有界环形窗口，供外部面板消费）
//     GET /api/meta              命令声明（分组、应答关系、周期），供外部面板配对
//
// 这三个端点都是纯 JSON，不含任何前端；prismtt 工作台消费它们做跨进程观测。
//
// 面板（Web 页面、图表、心跳曲线）属于工具层，见 prismtt。

// CommandMeta 是命令声明的观测视图。
type CommandMeta struct {
	Cmd      uint32        `json:"cmd"`
	Name     string        `json:"name"`
	Group    string        `json:"group"`
	NoReply  bool          `json:"no_reply"`
	IsReply  bool          `json:"is_reply"`
	ReplyOf  uint32        `json:"reply_of"`
	Periodic time.Duration `json:"periodic"`
}

// ObserveStatus 是 /api/state 返回的运行时状态。
type ObserveStatus struct {
	App     string   `json:"app"`
	Role    string   `json:"role"`
	Addr    string   `json:"addr"`
	PeerNum int      `json:"peers"`
	Devices []string `json:"devices"`
}

// Subscribe 在帧路径上挂一个订阅者，返回取消函数（可重复调用，幂等）。
//
// 订阅者必须非阻塞；不要在里面做 IO。取消只影响后续帧，已在途的帧仍会送达。
func (r *Runtime) Subscribe(h interaction.Hook) func() { return r.feed.add(h) }

// Hook 返回挂在帧路径上的分播点：往它上面加订阅者或在测试里直接打事件。
func (r *Runtime) Hook() interaction.Hook { return r.feed }

// Run 返回运行参数，供日志、指标、观测面板复用同一套声明：
// 协议暴露的 periodic / oneway / meta / groups，以及默认日志 Hook 要的 logger。
func (r *Runtime) Run() RunInfo {
	info := RunInfo{
		App:      r.cfg.Service.Name,
		Role:     r.cfg.Service.Role,
		Addr:     r.cfg.Service.Addr,
		ClientID: r.cfg.Service.ClientID,
		Logger:   r.log,
		Meta:     map[uint32]interaction.CommandMeta{},
	}
	if m, ok := r.protocol.(interface {
		Meta() map[uint32]interaction.CommandMeta
	}); ok {
		info.Meta = m.Meta()
	}
	info.Groups = make(map[uint32]string, len(info.Meta))
	info.Oneway = map[uint32]bool{}
	info.Periodic = map[uint32]time.Duration{}
	for cmd, m := range info.Meta {
		if m.Group != "" {
			info.Groups[cmd] = m.Group
		}
		if m.NoReply {
			info.Oneway[cmd] = true
		}
		if m.Periodic > 0 {
			info.Periodic[cmd] = m.Periodic
		}
	}
	return info
}

// RunInfo 是一个运行中的实例对观测方公开的全部声明。
type RunInfo struct {
	App      string
	Role     string
	Addr     string
	ClientID string
	Logger   *slog.Logger
	Meta     map[uint32]interaction.CommandMeta
	Groups   map[uint32]string
	Oneway   map[uint32]bool
	Periodic map[uint32]time.Duration
}

// Observe 是跨进程观测的连接信息。
type Observe struct {
	// Addr 是实际监听地址（ui.addr 配 127.0.0.1:0 时给出真实端口）。
	Addr string
	// Hook 是帧路径上的订阅点，等价于 Runtime.Hook()。
	Hook interaction.Hook
	// State 返回当前运行时状态。
	State func() ObserveStatus
}

// ToObserve 在运行中的实例上启动观测端点；需 config 中 [ui] 生效且 Addr 非空。
// 返回的 Close 由 Runtime.Shutdown 统一调用，业务无需手动关闭。
func (r *Runtime) ToObserve() (*Observe, error) {
	if r.observe == nil {
		return nil, fmt.Errorf("prism/assembly: observe disabled (set [ui] addr to expose it)")
	}
	if r.observe.ln == nil {
		return nil, fmt.Errorf("prism/assembly: observe endpoint not started yet (call Runtime.Start first)")
	}
	return &Observe{
		Addr:  r.observe.ln.Addr().String(),
		Hook:  r.hook,
		State: func() ObserveStatus { return describe(r) },
	}, nil
}

// observeServer 是 ToObserve 背后的最小 HTTP 端点。
type observeServer struct {
	status func() ObserveStatus
	state  func() any
	info   func() RunInfo

	ln  net.Listener
	srv *http.Server

	mu     sync.Mutex
	frames []ObservedFrame
}

// 观测窗口与面板保持一致：最近 500 帧。
const observeWindow = 500

// OnFrame 实现 interaction.Hook：把帧压成 JSON 存进环形窗口。
func (o *observeServer) OnFrame(e interaction.Event) {
	f := ObservedFrame{
		At: time.Now(), Dir: e.Dir, Cmd: e.Cmd, Msg: e.Msg,
		ClientID: e.ClientID,
		DurMs:    float64(e.Dur.Microseconds()) / 1000, Outcome: "ok",
	}
	if e.Err != nil {
		f.Outcome = "sys_err"
	}
	if e.Body != nil {
		if raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(e.Body); err == nil {
			f.Payload = string(raw)
		}
	}
	o.mu.Lock()
	if len(o.frames) >= observeWindow {
		o.frames = o.frames[1:]
	}
	o.frames = append(o.frames, f)
	o.mu.Unlock()
}

// ObservedFrame 是 /api/events 里的一帧。
type ObservedFrame struct {
	At       time.Time `json:"at"`
	Dir      string    `json:"dir"`
	Cmd      uint32    `json:"cmd"`
	Msg      string    `json:"msg"`
	ClientID string    `json:"client_id"`
	DurMs    float64   `json:"dur_ms"`
	Outcome  string    `json:"outcome"`
	Payload  string    `json:"payload"`
}

// ObserveMeta 是 /api/meta 里的一条命令声明。
type ObserveMeta struct {
	Cmd        uint32  `json:"cmd"`
	Group      string  `json:"group"`
	Msg        string  `json:"msg"`
	NoReply    bool    `json:"no_reply"`
	IsReply    bool    `json:"is_reply"`
	ReplyOf    uint32  `json:"reply_of"`
	PeriodicMs float64 `json:"periodic_ms"`
}

func (o *observeServer) events() []ObservedFrame {
	o.mu.Lock()
	defer o.mu.Unlock()
	out := make([]ObservedFrame, len(o.frames))
	copy(out, o.frames)
	return out
}

func (o *observeServer) metas() []ObserveMeta {
	if o.info == nil {
		return []ObserveMeta{}
	}
	info := o.info()
	out := make([]ObserveMeta, 0, len(info.Meta))
	for cmd, m := range info.Meta {
		out = append(out, ObserveMeta{
			Cmd: cmd, Group: m.Group, Msg: "", NoReply: m.NoReply, IsReply: m.IsReply,
			ReplyOf: m.ReplyOf, PeriodicMs: float64(m.Periodic.Microseconds()) / 1000,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cmd < out[j].Cmd })
	return out
}

func (o *observeServer) start(addr string, log *slog.Logger) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("step start: observe: %w", err)
	}
	o.ln = ln
	o.srv = &http.Server{Handler: o.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := o.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Warn("observe stopped", "err", err)
		}
	}()
	log.Info("observe", "url", "http://"+ln.Addr().String())
	return nil
}

func (o *observeServer) close(ctx context.Context) {
	if o.srv != nil {
		_ = o.srv.Shutdown(ctx)
	}
}

func (o *observeServer) routes() http.Handler {
	mux := http.NewServeMux()
	writeJSON := func(w http.ResponseWriter, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(v)
	}
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, o.state()) })
	mux.HandleFunc("/api/events", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, o.events()) })
	mux.HandleFunc("/api/meta", func(w http.ResponseWriter, _ *http.Request) { writeJSON(w, o.metas()) })
	return mux
}

// frameFeed 是多播点：把每一帧原样递给全部订阅者，最后交还给 inner（默认日志 Hook）。
//
// 订阅者可能在任意 goroutine 增删，而 OnFrame 在帧路径上高频执行，因此：
//   - 读路径只取一次切片快照，遍历期间不加锁；
//   - 写路径用 copy-on-write 换新切片，绝不原地改数组。
//
// 读到的快照因此永远稳定，也不需要拿订阅者去做接口比较（含 map/func 的实现不可比较）。
type frameFeed struct {
	inner interaction.Hook

	mu   sync.RWMutex
	subs []subEntry
	next uint64
}

// subEntry 用自增 id 标识订阅者：接口值不可比较，id 可以。
type subEntry struct {
	id   uint64
	hook interaction.Hook
}

func newFrameFeed(inner interaction.Hook) *frameFeed { return &frameFeed{inner: inner} }

// OnFrame 实现 interaction.Hook：先分发给订阅者，再给默认日志 Hook。
func (f *frameFeed) OnFrame(e interaction.Event) {
	f.mu.RLock()
	subs := f.subs
	f.mu.RUnlock()
	for _, s := range subs {
		s.hook.OnFrame(e)
	}
	if f.inner != nil {
		f.inner.OnFrame(e)
	}
}

// add 注册订阅者并返回取消函数；h 为 nil 时返回空操作。
func (f *frameFeed) add(h interaction.Hook) func() {
	if h == nil {
		return func() {}
	}
	f.mu.Lock()
	f.next++
	entry := subEntry{id: f.next, hook: h}
	old := f.subs
	subs := make([]subEntry, len(old)+1)
	copy(subs, old)
	subs[len(old)] = entry
	f.subs = subs
	f.mu.Unlock()

	var once sync.Once
	return func() { once.Do(func() { f.remove(entry.id) }) }
}

func (f *frameFeed) remove(id uint64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	old := f.subs
	subs := make([]subEntry, 0, len(old))
	for _, e := range old {
		if e.id != id {
			subs = append(subs, e)
		}
	}
	f.subs = subs
}

// emitLeave 把「设备离线」作为一条带 Err 的合成帧交给订阅者。
// 观测端据此立刻下线设备卡片，框架本身不保存设备视图。
func (f *frameFeed) emitLeave(clientID string) {
	if clientID == "" {
		return
	}
	f.OnFrame(interaction.Event{
		Dir:      "leave",
		ClientID: clientID,
		Err:      ErrPeerLeft,
	})
}

// ErrPeerLeft 标记离线合成帧；只在 Dir == "leave" 的事件上出现。
var ErrPeerLeft = errPeerLeft{}

type errPeerLeft struct{}

func (errPeerLeft) Error() string { return "peer left" }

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
