package ui

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"math"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"

	"example.com/prism/pkg/interaction"
)

// Prism UI：随 Runtime 启动的只读观测面板。
// 语义是"棱镜"：一束流量进入，按分组/方向折出不同颜色的谱线。

type uiEvent struct {
	At      time.Time `json:"at"`
	Dir     string    `json:"dir"`
	Cmd     uint32    `json:"cmd"`
	Msg     string    `json:"msg"`
	ClientID string    `json:"client_id"`
	Seq     uint64    `json:"seq"`
	DurMs   float64   `json:"dur_ms"`
	Outcome string    `json:"outcome"`
	Payload string    `json:"payload"`
}

type uiCounter struct {
	Cmd    uint32  `json:"cmd"`
	Msg    string  `json:"msg"`
	Total  int64   `json:"total"`
	Errors int64   `json:"errors"`
	AvgMs  float64 `json:"avg_ms"`
	dur    time.Duration
}

type uiPulse struct {
	Period    time.Duration
	Beats     int64
	Last      time.Time
	Intervals []float64 // ms，保留最近 24 个
}

type uiDevice struct {
	Frames    int64
	Last      time.Time
	Beats     int64
	LastBeat  time.Time
	Intervals []float64
}

type uiState struct {
	mu       sync.Mutex
	started  time.Time
	events   []uiEvent
	counters map[uint32]*uiCounter
	names    map[uint32]string
	periodic map[uint32]time.Duration
	pulses   map[uint32]*uiPulse
	devices  map[string]*uiDevice
}

func newUIState() *uiState {
	return &uiState{started: time.Now(), counters: map[uint32]*uiCounter{}, names: map[uint32]string{}, pulses: map[uint32]*uiPulse{}, devices: map[string]*uiDevice{}}
}

// dropDevice 在设备离线时立刻从面板移除。
func (u *uiState) dropDevice(id string) {
	u.mu.Lock()
	// 仅移除设备卡；历史帧保留到自然滑出窗口，
	// 否则其登录请求（绑定前 device 为空）会变成孤立请求。
	delete(u.devices, id)
	u.mu.Unlock()
}

func (u *uiState) record(e interaction.Event) {
	u.mu.Lock()
	defer u.mu.Unlock()

	ev := uiEvent{
		At: time.Now(), Dir: e.Dir, Cmd: e.Cmd, Msg: e.Msg, ClientID: e.ClientID,
		Seq: e.Seq, DurMs: float64(e.Dur.Microseconds()) / 1000, Outcome: "ok",
	}
	if e.Err != nil {
		ev.Outcome = "sys_err"
	}
	if e.Body != nil {
		ev.Payload = compactBody(e.Body)
	}
	if len(u.events) == 500 {
		u.events = u.events[1:]
	}
	u.events = append(u.events, ev)

	u.names[e.Cmd] = e.Msg
	if e.ClientID != "" {
		d := u.devices[e.ClientID]
		if d == nil {
			d = &uiDevice{}
			u.devices[e.ClientID] = d
		}
		d.Frames++
		d.Last = ev.At
	}
	if period, ok := u.periodic[e.Cmd]; ok {
		p := u.pulses[e.Cmd]
		if p == nil {
			p = &uiPulse{Period: period}
			u.pulses[e.Cmd] = p
		}
		now := ev.At
		if !p.Last.IsZero() {
			ms := float64(now.Sub(p.Last).Microseconds()) / 1000
			p.Intervals = append(p.Intervals, ms)
			if len(p.Intervals) > 24 {
				p.Intervals = p.Intervals[1:]
			}
		}
		p.Last = now
		p.Beats++

		// 设备维度按各自的击拍时间算间隔，避免多设备混算
		if e.ClientID != "" {
			if d := u.devices[e.ClientID]; d != nil {
				if !d.LastBeat.IsZero() {
					ms := float64(now.Sub(d.LastBeat).Microseconds()) / 1000
					d.Intervals = append(d.Intervals, ms)
					if len(d.Intervals) > 8 {
						d.Intervals = d.Intervals[1:]
					}
				}
				d.LastBeat = now
				d.Beats++
			}
		}
	}
	c := u.counters[e.Cmd]
	if c == nil {
		c = &uiCounter{Cmd: e.Cmd, Msg: e.Msg}
		u.counters[e.Cmd] = c
	}
	c.Total++
	c.dur += e.Dur
	c.AvgMs = float64(c.dur.Microseconds()) / 1000 / float64(c.Total)
	if e.Err != nil {
		c.Errors++
	}
}

// Hook 把帧事件转发给原有 Hook，同时喂给面板。
type Hook struct {
	Inner interaction.Hook
	State *uiState
}

// OnFrame 实现 interaction.Hook。
func (h Hook) OnFrame(e interaction.Event) {
	if h.State != nil {
		h.State.record(e)
	}
	if h.Inner != nil {
		h.Inner.OnFrame(e)
	}
}

// Options 描述面板要展示的静态信息与外部查询钩子。
type Options struct {
	App         string
	Role        string
	Addr        string
	ClientLabel string // 流向显示名，缺省 client
	ServerLabel string // 缺省 server
	Groups  map[uint32]string
	Meta    map[uint32]interaction.CommandMeta
	Peers   func() int
	Devices func() []string
}

// Server 是只读观测面板的 HTTP 服务。
type Server struct {
	state *uiState
	log   *slog.Logger
	opts  Options
	ln    net.Listener
	srv   *http.Server
}

// NewState 创建观测状态；periodic 用于心跳统计。
func NewState(periodic map[uint32]time.Duration) *uiState {
	st := newUIState()
	st.periodic = periodic
	return st
}

// NewServer 构造面板；addr 由 Start 提供。
func NewServer(opts Options, st *uiState, log *slog.Logger) *Server {
	return &Server{state: st, log: log, opts: opts}
}

func (u *Server) Start(addr string) error {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("prism/assembly: ui: %w", err)
	}
	u.ln = ln
	u.srv = &http.Server{Handler: u.routes(), ReadHeaderTimeout: 5 * time.Second}
	go func() {
		if err := u.srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			u.log.Warn("ui stopped", "err", err)
		}
	}()
	u.log.Info("ui", "url", "http://"+ln.Addr().String())
	return nil
}

// dropDevice 让面板立刻移除离线设备。
func (u *Server) DropClient(id string) {
	if u == nil || id == "" {
		return
	}
	u.state.dropDevice(id)
}

func (u *Server) Close(ctx context.Context) {
	if u.srv != nil {
		_ = u.srv.Shutdown(ctx)
	}
}

func (u *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/static/style.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, must-revalidate")
		_, _ = w.Write(styleCSS)
	})
	mux.HandleFunc("/static/app.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, must-revalidate")
		_, _ = w.Write(appJS)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store, must-revalidate")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("/api/state", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(u.snapshot())
	})
	return mux
}

type uiSnapshot struct {
	App         string         `json:"app"`
	ClientLabel string         `json:"client_label"`
	ServerLabel string         `json:"server_label"`
	Role        string         `json:"role"`
	Addr     string         `json:"addr"`
	UptimeS  float64        `json:"uptime_s"`
	Frames   int            `json:"frames"`
	Counters []uiCounter    `json:"counters"`
	Events   []uiEvent      `json:"events"`
	Groups   []uiGroup      `json:"groups"`
	Peers    int            `json:"peers"`
	Devices  []uiDeviceView `json:"devices"`
	Meta     []uiMeta       `json:"meta"`
	Pulse    []uiPulseView  `json:"pulse"`
}

type uiMeta struct {
	Cmd        uint32  `json:"cmd"`
	Group      string  `json:"group"`
	NoReply    bool    `json:"no_reply"`
	IsReply    bool    `json:"is_reply"`
	ReplyOf    uint32  `json:"reply_of"`
	PeriodicMs float64 `json:"periodic_ms"`
}

type uiDeviceView struct {
	ID     string  `json:"id"`
	Frames int64   `json:"frames"`
	Beats  int64   `json:"beats"`
	BPM    float64 `json:"bpm"`
	LastMs float64 `json:"last_ms"`
	Online bool    `json:"online"`
}

type uiPulseView struct {
	Cmd       uint32    `json:"cmd"`
	Name      string    `json:"name"`
	PeriodMs  float64   `json:"period_ms"`
	BPM       float64   `json:"bpm"`
	Beats     int64     `json:"beats"`
	JitterMs  float64   `json:"jitter_ms"`
	LastMs    float64   `json:"last_ms"`
	Intervals []float64 `json:"intervals"`
}

type uiGroup struct {
	Cmd   uint32 `json:"cmd"`
	Name  string `json:"name"`
	Group string `json:"group"`
	Msg   string `json:"msg"`
}

func (u *Server) snapshot() uiSnapshot {
	u.state.mu.Lock()
	defer u.state.mu.Unlock()

	s := uiSnapshot{
		App:         u.opts.App,
		ClientLabel: orDefault(u.opts.ClientLabel, "client"),
		ServerLabel: orDefault(u.opts.ServerLabel, "server"),
		Role:        u.opts.Role,
		Addr:        u.opts.Addr,
		UptimeS: time.Since(u.state.started).Seconds(),
		Frames:  len(u.state.events),
	}
	if u.opts.Peers != nil {
		s.Peers = u.opts.Peers()
	}
	for _, c := range u.state.counters {
		s.Counters = append(s.Counters, *c)
	}
	sort.Slice(s.Counters, func(i, j int) bool { return s.Counters[i].Cmd < s.Counters[j].Cmd })
	for cmd, group := range u.opts.Groups {
		s.Groups = append(s.Groups, uiGroup{Cmd: cmd, Group: group, Msg: u.state.names[cmd]})
	}
	sort.Slice(s.Groups, func(i, j int) bool { return s.Groups[i].Cmd < s.Groups[j].Cmd })
	for i := len(u.state.events) - 1; i >= 0 && len(s.Events) < 120; i-- {
		s.Events = append(s.Events, u.state.events[i])
	}
	for cmd, p := range u.state.pulses {
		v := uiPulseView{
			Cmd: cmd, Name: u.state.names[cmd],
			PeriodMs:  float64(p.Period.Microseconds()) / 1000,
			Beats:     p.Beats,
			Intervals: append([]float64(nil), p.Intervals...),
		}
		if !p.Last.IsZero() {
			v.LastMs = float64(time.Since(p.Last).Microseconds()) / 1000
		}
		if n := len(p.Intervals); n >= 2 {
			var sum float64
			for _, x := range p.Intervals {
				sum += x
			}
			avg := sum / float64(n)
			if avg > 0 {
				v.BPM = 60000 / avg
			}
			var sq float64
			for _, x := range p.Intervals {
				sq += (x - avg) * (x - avg)
			}
			v.JitterMs = math.Sqrt(sq / float64(n))
		} else if v.PeriodMs > 0 {
			v.BPM = 60000 / v.PeriodMs
		}
		s.Pulse = append(s.Pulse, v)
	}
	sort.Slice(s.Pulse, func(i, j int) bool { return s.Pulse[i].Cmd < s.Pulse[j].Cmd })

	online := map[string]struct{}{}
	if u.opts.Devices != nil {
		for _, id := range u.opts.Devices() {
			online[id] = struct{}{}
		}
	}
	for id, d := range u.state.devices {
		v := uiDeviceView{ID: id, Frames: d.Frames, Beats: d.Beats}
		if !d.Last.IsZero() {
			v.LastMs = float64(time.Since(d.Last).Microseconds()) / 1000
		}
		if n := len(d.Intervals); n > 0 {
			var sum float64
			for _, x := range d.Intervals {
				sum += x
			}
			if avg := sum / float64(n); avg > 0 {
				v.BPM = 60000 / avg
			}
		}
		_, v.Online = online[id]
		s.Devices = append(s.Devices, v)
	}
	sort.Slice(s.Devices, func(i, j int) bool { return s.Devices[i].ID < s.Devices[j].ID })
	for cmd, m := range u.opts.Meta {
		s.Meta = append(s.Meta, uiMeta{
			Cmd: cmd, Group: m.Group, NoReply: m.NoReply, IsReply: m.IsReply, ReplyOf: m.ReplyOf,
			PeriodicMs: float64(m.Periodic.Microseconds()) / 1000,
		})
	}
	sort.Slice(s.Meta, func(i, j int) bool { return s.Meta[i].Cmd < s.Meta[j].Cmd })
	return s
}

// compactBody 把消息体压成一行 JSON，过长截断，供面板展示。
func compactBody(m proto.Message) string {
	raw, err := protojson.MarshalOptions{UseProtoNames: true, EmitUnpopulated: false}.Marshal(m)
	if err != nil {
		return ""
	}
	txt := strings.Join(strings.Fields(string(raw)), " ")
	const max = 320
	if len(txt) > max {
		txt = txt[:max] + " …"
	}
	return txt
}

// orDefault 返回 s，为空时返回 def。
func orDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
