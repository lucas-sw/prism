package assembly

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"

	"example.com/prism/internal/ui"
	pframe "example.com/prism/pkg/frame"
	"example.com/prism/pkg/interaction"
	pnet "example.com/prism/pkg/net"
	"example.com/prism/pkg/session"
)

// Protocol 是生成的协议表：判应答 + 编解码 + 取 seq。
type Protocol interface {
	session.Matcher
	interaction.Codec
}

// Blueprint 是装配输入：全部来自生成物与业务实现。
type Blueprint struct {
	Protocol  Protocol
	Handlers  map[uint32]interaction.Handler
	Tasks     []interaction.Task
	Transport pnet.Transport
	Logger    *slog.Logger
	Hook      interaction.Hook // nil → 默认 slog Hook

	LoginCmd uint32
	LoginKey func(proto.Message) string

	// OnReconnect 在客户端断线重拨成功后回调，业务在此重新登录。
	OnReconnect func(ctx context.Context, peer *session.Peer)
	SetupPeer   func(*session.Peer)
	Middleware  []interaction.Middleware

	// 在线状态回调：框架只提供事件，不做持久化补传。
	OnOnline  func(clientID string)
	OnOffline func(clientID string)
}

// Steps 是精简后的装配步骤（5 步）。
var Steps = []string{"validate", "build-transport", "build-pipeline", "build-scheduler", "banner"}

// Runtime 是装配结果；Build 结束时不存在任何连接。
type Runtime struct {
	ui *ui.Server

	cfg       Config
	protocol  Protocol
	transport pnet.Transport
	wirer     pnet.Wirer
	framer    pframe.Framer
	pipes     map[uint32]*interaction.Pipeline
	sched     *interaction.Scheduler
	eg        *interaction.Egress
	hook      interaction.Hook
	log       *slog.Logger
	bp        Blueprint

	reg *session.PeerRegistry
	srv *session.Server

	mu   sync.RWMutex
	peer *session.Peer
}

// Build 装配实例，不产生网络副作用。
func Build(cfg Config, bp Blueprint) (*Runtime, error) {
	// ① validate
	if err := cfg.Validate(); err != nil {
		return nil, fmt.Errorf("step validate: %w", err)
	}
	if bp.Protocol == nil {
		return nil, fmt.Errorf("step validate: protocol is required")
	}

	logger := bp.Logger
	if logger == nil {
		logger = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: parseLevel(cfg.Log.Level)}))
	}
	periodic := map[uint32]time.Duration{}
	if pr, ok := bp.Protocol.(interface {
		Periodic() map[uint32]time.Duration
	}); ok {
		periodic = pr.Periodic()
	}
	oneway := map[uint32]bool{}
	meta := map[uint32]interaction.CommandMeta{}
	if m, ok := bp.Protocol.(interface {
		Meta() map[uint32]interaction.CommandMeta
	}); ok {
		meta = m.Meta()
		for cmd, cm := range meta {
			if cm.NoReply {
				oneway[cmd] = true
			}
		}
	}
	hook := bp.Hook
	if hook == nil {
		hook = NewSlogHook(logger, periodic, oneway)
	}
	uiState := ui.NewState(periodic)
	if cfg.UI.Addr != "" {
		hook = ui.Hook{Inner: hook, State: uiState}
	}
	groups := map[uint32]string{}
	if g, ok := bp.Protocol.(interface{ Groups() map[uint32]string }); ok {
		groups = g.Groups()
	}

	// ② build-transport：协议声明优先，运行时配置只做可选覆盖
	framing := cfg.Protocol.Framing
	if f, ok := bp.Protocol.(interface{ Framing() string }); ok {
		if framing != "" && framing != f.Framing() {
			return nil, fmt.Errorf("step validate: framing %q in config != %q declared by protocol", framing, f.Framing())
		}
		framing = f.Framing()
	}
	w, err := buildWirer(framing)
	if err != nil {
		return nil, fmt.Errorf("step build-transport: %w", err)
	}
	f, err := buildFramer(framing)
	if err != nil {
		return nil, fmt.Errorf("step build-transport: %w", err)
	}

	// ③ build-pipeline
	pipes := make(map[uint32]*interaction.Pipeline, len(bp.Handlers))
	for cmd, h := range bp.Handlers {
		pipes[cmd] = interaction.NewPipeline(bp.Protocol, h, bp.Middleware, hook)
	}

	// ④ build-scheduler
	sched := interaction.NewScheduler()
	for _, t := range bp.Tasks {
		if err := sched.Add(t); err != nil {
			return nil, fmt.Errorf("step build-scheduler: %w", err)
		}
	}

	tr := bp.Transport
	if tr == nil {
		tr = pnet.TCP{}
	}

	r := &Runtime{
		cfg:       cfg,
		protocol:  bp.Protocol,
		transport: tr,
		wirer:     w,
		framer:    f,
		pipes:     pipes,
		sched:     sched,
		eg:        interaction.NewEgress(bp.Protocol, time.Duration(cfg.Protocol.Timeout)*time.Second, interaction.RetryPolicy{}, hook),
		hook:      hook,
		log:       logger,
		bp:        bp,
		reg:       session.NewPeerRegistry(),
	}
	if cfg.UI.Addr != "" {
		r.ui = ui.NewServer(ui.Options{
			App:         cfg.Service.Name,
			Role:        cfg.Service.Role,
			Addr:        cfg.Service.Addr,
			ClientLabel: cfg.UI.ClientLabel,
			ServerLabel: cfg.UI.ServerLabel,
			Groups:  groups,
			Meta:    meta,
			Peers:   func() int { return r.reg.Len() },
			Devices: func() []string { return r.reg.Devices() },
		}, uiState, logger)
	}

	// ⑤ banner（同时是 ready）
	r.banner()
	return r, nil
}

func (r *Runtime) banner() {
	cmds := len(r.bp.Handlers)
	if r.cfg.Protocol.Commands > 0 {
		cmds = r.cfg.Protocol.Commands
	}
	r.log.Info("banner",
		"app", r.cfg.Service.Name,
		"role", r.cfg.Service.Role,
		"addr", r.cfg.Service.Addr,
		"client_id", r.cfg.Service.ClientID,
		"commands", cmds,
		"hook", "slog",
		"steps", len(Steps),
	)
}

// Start 是唯一的网络副作用点。
func (r *Runtime) Start(ctx context.Context) error {
	build := func(p *session.Peer) map[uint32]session.HandlerFunc {
		if r.bp.SetupPeer != nil {
			r.bp.SetupPeer(p)
		}
		// 入站应答不经过 pipeline，这里补观测事件。
		p.SetObserver(func(f session.Frame) {
			var body proto.Message
			if msg, err := r.protocol.Decode(f.Cmd, f.Payload); err == nil {
				body = msg
			}
			r.hook.OnFrame(interaction.Event{
				Dir: "in", Cmd: f.Cmd, Seq: f.Seq, ClientID: f.ClientID,
				Msg: interaction.MessageName(body), Body: body,
			})
		})
		go func() {
			<-p.Done()
			r.onDisconnect(p)
		}()
		m := make(map[uint32]session.HandlerFunc, len(r.pipes))
		for cmd := range r.pipes {
			cmd := cmd
			m[cmd] = func(parent context.Context, f session.Frame) ([]byte, error) {
				start := time.Now()
				pipe := r.pipes[f.Cmd]
				if pipe == nil {
					return nil, interaction.ErrUnknownCommand
				}
				c := interaction.NewContext(parent, p, f.ClientID, f.Cmd, f.Seq, f.Payload)
				if err := pipe.Serve(c); err != nil {
					return nil, err
				}
				if cmd == r.bp.LoginCmd && r.bp.LoginKey != nil && c.Req != nil && c.Err == nil {
					if key := r.bp.LoginKey(c.Req); key != "" {
						if err := r.reg.Bind(p, key); err != nil {
							return nil, err
						}
						r.onLogin(p, key)
					}
				}
				if c.Replied {
					if replyCmd, ok := r.protocol.ReplyOf(f.Cmd); ok {
						var body proto.Message
						if msg, err := r.protocol.Decode(replyCmd, c.ReplyRaw); err == nil {
							body = msg
						}
						r.hook.OnFrame(interaction.Event{
							Dir: "out", Cmd: replyCmd, Seq: f.Seq, ClientID: p.ClientID(),
							Msg: interaction.MessageName(body), Body: body, Dur: time.Since(start),
						})
					}
				}
				return c.ReplyRaw, nil
			}
		}
		return m
	}

	switch r.cfg.Service.Role {
	case "server":
		srv, err := session.ListenWith(r.reg, r.transport, r.cfg.Service.Addr, r.wirer, r.framer, r.protocol, build)
		if err != nil {
			return fmt.Errorf("step start: %w", err)
		}
		r.srv = srv
		r.sched.Start()
		r.sched.Pause() // 登录成功前不跑定时任务
		r.log.Info("listen", "addr", srv.Addr(), "role", "server")
	case "client":
		peer, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wirer, r.framer, r.protocol, r.cfg.Service.ClientID, build)
		if err != nil {
			return fmt.Errorf("step start: %w", err)
		}
		r.mu.Lock()
		r.peer = peer
		r.mu.Unlock()
		r.sched.Start()
		r.log.Info("dial", "addr", r.cfg.Service.Addr, "role", "client", "client_id", r.cfg.Service.ClientID)
		if r.cfg.Service.ReconnectEvery > 0 {
			go r.reconnectLoop(ctx, build)
		}
	default:
		return fmt.Errorf("step start: unsupported role %q", r.cfg.Service.Role)
	}
	if r.cfg.UI.Addr != "" && r.ui != nil {
		if err := r.ui.Start(r.cfg.UI.Addr); err != nil {
			return err
		}
	}
	return nil
}

func (r *Runtime) onLogin(p *session.Peer, device string) {
	r.sched.Resume()
	r.log.Info("online", "client_id", device)
	if r.bp.OnOnline != nil {
		r.bp.OnOnline(device)
	}
}

func (r *Runtime) onDisconnect(p *session.Peer) {
	r.sched.Pause()
	device := p.ClientID()
	if r.ui != nil {
		r.ui.DropClient(device)
	}
	r.log.Info("offline", "client_id", device)
	if device != "" && r.bp.OnOffline != nil {
		r.bp.OnOffline(device)
	}
}

// Shutdown 有序关闭：停止接收 → 等待在途 → 停止调度 → 关闭连接。
func (r *Runtime) Shutdown(ctx context.Context) error {
	if r.ui != nil {
		r.ui.Close(ctx)
	}
	if r.srv != nil {
		_ = r.srv.StopAccept()
		if err := r.srv.Drain(ctx); err != nil {
			_ = r.srv.CloseAll()
			return err
		}
	}
	r.sched.Stop()
	if r.srv != nil {
		return r.srv.CloseAll()
	}
	if r.peer != nil {
		return r.peer.Close()
	}
	return nil
}

// Peers 返回全部连接。
func (r *Runtime) Peers() []*session.Peer {
	if r.srv != nil {
		return r.srv.Peers()
	}
	r.mu.RLock()
	p := r.peer
	r.mu.RUnlock()
	if p != nil {
		return []*session.Peer{p}
	}
	return nil
}

// To 按设备身份寻址。
func (r *Runtime) To(clientID string) (*session.Peer, bool) { return r.reg.To(clientID) }

// Peer 按设备身份取连接；不在线返回 ErrOffline。
func (r *Runtime) Peer(clientID string) (*session.Peer, error) {
	p, ok := r.reg.To(clientID)
	if !ok {
		return nil, session.ErrOffline
	}
	select {
	case <-p.Done():
		return nil, session.ErrOffline
	default:
	}
	return p, nil
}

// Egress 暴露出站能力。
func (r *Runtime) Egress() *interaction.Egress { return r.eg }

// Scheduler 暴露调度器。
func (r *Runtime) Scheduler() *interaction.Scheduler { return r.sched }

func parseLevel(s string) slog.Level {
	switch s {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func buildWirer(framing string) (pnet.Wirer, error) {
	switch framing {
	case "cmd16", "length16":
		return pnet.LengthPrefixWirer{}, nil
	default:
		return nil, fmt.Errorf("unsupported framing %q", framing)
	}
}

func buildFramer(framing string) (pframe.Framer, error) {
	switch framing {
	case "cmd16", "length16":
		return pframe.CmdPrefixFramer{}, nil
	default:
		return nil, fmt.Errorf("unsupported framing %q", framing)
	}
}

// reconnectLoop 在连接断开后按退避重拨；成功后回调业务重新登录。
func (r *Runtime) reconnectLoop(ctx context.Context, build func(*session.Peer) map[uint32]session.HandlerFunc) {
	backoff := r.cfg.Service.ReconnectEvery
	base := backoff
	for {
		r.mu.RLock()
		p := r.peer
		r.mu.RUnlock()
		if p == nil {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-p.Done():
		}

		r.log.Warn("disconnect", "client_id", p.ClientID(), "retry_in", backoff.String())
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			np, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wirer, r.framer, r.protocol, r.cfg.Service.ClientID, build)
			if err != nil {
				backoff *= 2
				if backoff > 5*time.Second {
					backoff = 5 * time.Second
				}
				r.log.Warn("reconnect failed", "err", err, "next_in", backoff.String())
				continue
			}
			r.mu.Lock()
			r.peer = np
			r.mu.Unlock()
			backoff = base
			r.log.Info("reconnected", "addr", r.cfg.Service.Addr, "client_id", np.ClientID())
			if r.bp.OnReconnect != nil {
				r.bp.OnReconnect(ctx, np)
			}
			break
		}
	}
}
