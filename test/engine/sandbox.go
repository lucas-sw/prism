package engine

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Event 是观测到的一帧。
type Event struct {
	At       time.Time `json:"at"`
	Dir      string    `json:"dir"`
	Cmd      uint32    `json:"cmd"`
	Name     string    `json:"name"`
	ClientID string    `json:"client_id"`
	Seq      uint64    `json:"seq"`
	DurMs    float64   `json:"dur_ms"`
	Outcome  string    `json:"outcome"`
	Payload  string    `json:"payload"`
}

// Sandbox 是一次运行的全部运行时资源。
type Sandbox struct {
	RunID    string
	Adapter  Adapter
	Topology string
	Addr     string
	ClientID string

	ctx    context.Context
	cancel context.CancelFunc

	Server *assembly.Runtime
	Client *assembly.Runtime

	mu     sync.Mutex
	events []Event
	hook   interaction.Hook

	log *slog.Logger
}

// NewSandbox 创建一次运行的沙箱。
func NewSandbox(adapter Adapter, topology, addr, clientID string) *Sandbox {
	ctx, cancel := context.WithCancel(context.Background())
	sb := &Sandbox{
		RunID:    fmt.Sprintf("run-%d", time.Now().UnixNano()),
		Adapter:  adapter,
		Topology: topology,
		Addr:     addr,
		ClientID: clientID,
		ctx:      ctx,
		cancel:   cancel,
		log:      slog.New(slog.NewTextHandler(discard{}, &slog.HandlerOptions{Level: slog.LevelWarn})),
	}
	sb.hook = observeHook{sb: sb}
	return sb
}

type discard struct{}

func (discard) Write(p []byte) (int, error) { return len(p), nil }

// observeHook 把帧事件记进沙箱。
type observeHook struct{ sb *Sandbox }

func (h observeHook) OnFrame(e interaction.Event) {
	h.sb.mu.Lock()
	defer h.sb.mu.Unlock()
	h.sb.record(e)
}

func (s *Sandbox) record(e interaction.Event) {
	ev := Event{
		At: time.Now(), Dir: e.Dir, Cmd: e.Cmd, Name: e.Msg,
		ClientID: e.ClientID, Seq: e.Seq,
		DurMs: float64(e.Dur.Microseconds()) / 1000, Outcome: "ok", Payload: payloadJSON(e.Body),
	}
	if e.Err != nil {
		ev.Outcome = "sys_err"
	}
	if len(s.events) >= 2000 {
		s.events = s.events[1:]
	}
	s.events = append(s.events, ev)
}

// Events 返回当前快照。
func (s *Sandbox) Events() []Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Event, len(s.events))
	copy(out, s.events)
	return out
}

// Start 按拓扑启动沙箱。
func (s *Sandbox) Start(cfg assembly.Config) error {
	tr := pnet.NewInProcessTransport()

	if s.Topology == "loopback" || s.Topology == "server_only" {
		srvCfg := cfg
		srvCfg.Service.Role = "server"
		srvCfg.Service.Addr = s.Addr
		srvCfg.UI.Addr = ""

		rt, err := assembly.Build(srvCfg, assembly.Blueprint{
			Protocol:  s.Adapter.ServerProtocol(),
			SetupPeer: s.Adapter.ServerSetup(),
			LoginCmd:  s.Adapter.LoginCmd(),
			LoginKey:  s.Adapter.BindKey,
			Handlers:  s.Adapter.ServerHandlers(),
			Tasks:     s.Adapter.ServerTasks(),
			Transport: tr,
			Logger:    s.log,
			Hook:      s.hook,
		})
		if err != nil {
			return fmt.Errorf("build server: %w", err)
		}
		if err := rt.Start(s.ctx); err != nil {
			return fmt.Errorf("start server: %w", err)
		}
		s.Server = rt
	}

	if s.Topology == "loopback" || s.Topology == "client_only" {
		cliCfg := cfg
		cliCfg.Service.Role = "client"
		cliCfg.Service.Addr = s.Addr
		cliCfg.Service.ClientID = s.ClientID
		cliCfg.UI.Addr = ""
		cliCfg.Service.Reconnect = "1s"

		rt, err := assembly.Build(cliCfg, assembly.Blueprint{
			Protocol:  s.Adapter.ClientProtocol(),
			SetupPeer: s.Adapter.ClientSetup(),
			Handlers:  s.Adapter.ClientHandlers(),
			Tasks:     s.Adapter.ClientTasks(),
			Transport: tr,
			Logger:    s.log,
			Hook:      s.hook,
		})
		if err != nil {
			return fmt.Errorf("build client: %w", err)
		}
		if err := rt.Start(s.ctx); err != nil {
			return fmt.Errorf("start client: %w", err)
		}
		s.Client = rt
	}
	return nil
}

// Stop 有序关闭沙箱。
func (s *Sandbox) Stop() {
	s.cancel()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if s.Client != nil {
		_ = s.Client.Shutdown(ctx)
	}
	if s.Server != nil {
		_ = s.Server.Shutdown(ctx)
	}
}

// Peer 返回客户端侧连接（loopback 用）。
func (s *Sandbox) Peer() *session.Peer {
	if s.Client == nil {
		return nil
	}
	ps := s.Client.Peers()
	if len(ps) == 0 {
		return nil
	}
	return ps[0]
}

// payloadJSON 把消息压成一行 JSON。
func payloadJSON(m proto.Message) string {
	if m == nil {
		return ""
	}
	raw, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(m)
	if err != nil {
		return ""
	}
	s := strings.Join(strings.Fields(string(raw)), " ")
	if len(s) > 400 {
		s = s[:400] + "…"
	}
	return s
}
