package assembly

import (
	"context"
	"errors"
	"fmt"
	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/observe"
	"github.com/lucas-sw/prism/pkg/trace"
	"io"
	"log/slog"
	"os"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/pkg/wire"
	"google.golang.org/protobuf/proto"
)

// Protocol 是生成的协议表：判应答 + 编解码 + 取 seq。
type Protocol interface {
	session.Matcher
	interaction.Codec
}

// Blueprint 是装配输入：全部来自生成物与业务实现。
type Blueprint struct {
	Protocol Protocol
	Handlers map[uint32]interaction.Handler
	// Setup 在「运行时核心已就绪、尚未开始收包」的时机回调：
	// rt.Egress()、rt.ClientConn()、rt.Sender() 都已可用，业务可以据此构造
	// 自己的 handler，并在构造时直接注入出站能力，而不是先 New 再 SetXXX 打补丁。
	//
	// 返回值与 Handlers 语义完全一致，会被挂载为入站分发表。
	// 与 Handlers 互斥（同时设置直接报错），避免静默覆盖。
	// 返回 error 时 Build 会执行已注册的 OnClose 钩子再返回错误。
	Setup     func(rt *Runtime) (map[uint32]interaction.Handler, error)
	Tasks     []interaction.Task
	Transport pnet.Transport
	Logger    *slog.Logger
	// Log 是 prism 的结构化日志器（可选）。
	//
	// 不设置时框架按服务名创建默认实例（终端彩色文本）。
	// 业务要接入自己的采集端时，在这里传 log.New(..., log.WithSink(mySink))。
	Log  *log.Logger
	Hook interaction.Hook // nil → 默认 slog Hook

	LoginCmd uint32
	// ErrorResponder 可选：handler 返回 (nil, err) 时构造协议错误应答。
	// nil 表示保持默认行为（不回包，对端等待超时）。
	ErrorResponder session.ErrorResponder
	// LoginKey 从登录请求消息中取身份（兼容旧用法）。
	LoginKey func(proto.Message) string
	// LoginKeyFrame 从完整入站帧中取身份，优先级高于 LoginKey。
	//
	// 用于身份来自信封而非业务消息的协议（如终端号在 Packet 外层）：
	// LoginKeyFrame 可从帧里读取身份（如帧头带的终端地址）。
	LoginKeyFrame func(f session.Frame) string

	// LoginBind 可选：登录成功前校验身份，并决定实际绑定的身份键。
	//
	// 契约声明了 bind 时，生成的 bind.go 会装上它（见 RegisterLoginBind）：
	// 身份缺失或非法一律当作登录失败——回包失败应答并断开连接，
	// 而不是静默不绑定。静默不绑定会让服务端既寻址不到这台设备，
	// 又没有任何报错，是最难排查的一类故障。
	LoginBind LoginBinder

	// RequireLogin 为真时，服务端在未登记身份前只接受登录帧。
	//
	// 契约声明了 bind 的服务端自动开启：连接建立后第一件事就是登录，
	// 在此之前发来的业务帧一律拒绝——否则业务会在「ClientID 为空」的
	// 半就绪连接上执行，既无法定向回包，也可能触碰不该放开的能力。
	RequireLogin bool

	// OnReconnect 在客户端断线重拨成功后回调，业务在此重新登录。
	// 返回 nil 表示重新登录成功，框架恢复周期任务；
	// 返回非 nil 时框架保持暂停并继续退避重连，避免在半就绪状态推送。
	OnReconnect func(ctx context.Context, peer *session.Peer) error
	SetupPeer   func(*session.Peer)
	Middleware  []interaction.Middleware

	// Wire 是本服务的线格式工厂：每条连接调用一次。
	//
	// 为空时按 ProtocolConfig.Framing 取内置实现（cmd16 / cmd32）；
	// 私有二进制协议由业务提供实现并在这里注入——生成的 New 会把
	// 契约 [codec] 里的自定义实现接到这里。
	Wire wire.CodecFactory

	// 在线状态回调：框架只提供事件，不做持久化补传。
	OnOnline  func(clientID string)
	OnOffline func(clientID string)
	// OnOfflineReason 是带原因的离线回调（eof / lease / kick / shutdown）。
	OnOfflineReason func(clientID, reason string)
	// Lease 是空闲租约：超过该时长没有收到任何入站帧就判定离线并关闭连接。
	// 0 表示关闭（只依赖 TCP 断开）。
	Lease time.Duration

	// OnListen 在监听端真正开始 accept 之后回调，参数是实际地址（:0 时已解析）。
	//
	// 只用于「启动顺序」这类需要等待就绪的场景：app 层据此确认 server 已可连，
	// 再拉起依赖它的 client。业务不要在这里做耗时操作，它在 Start 的同步路径上。
	OnListen func(addr string)
}

// steps 是装配步骤数（仅用于横幅展示）。
const steps = 5

// Runtime 是装配结果；Build 结束时不存在任何连接。
//
// 框架本身不含任何观测面板：需要面板时由外部在本进程内调用 Subscribe，
// 或用 Hook + ToObserve 把运行时状态交给独立进程（如 prismtt serve）。
type Runtime struct {
	feed    *frameFeed
	observe *observeServer

	cfg       Config
	protocol  Protocol
	transport pnet.Transport
	wire      wire.CodecFactory
	pipes     map[uint32]*interaction.Pipeline
	sched     *interaction.Scheduler
	eg        *interaction.Egress
	hook      interaction.Hook
	log       *slog.Logger
	plog      *log.Logger
	unobserve func()
	bp        Blueprint

	reg *session.PeerRegistry
	srv *session.Server

	// jobs 是可持久化任务的运行器（可选）。
	// 框架在「启动完成」与「登录成功」各扫一次，把任务交回业务。
	jobs *interaction.JobRunner

	mu   sync.RWMutex
	peer *session.Peer

	// done 在 Shutdown 时关闭：连接级上下文据此取消，业务长任务能退出。
	done     chan struct{}
	doneOnce sync.Once

	// 关闭钩子：Setup 里创建的后台任务靠它随运行时一起优雅退出。
	// 按注册的逆序执行，且只执行一次（Shutdown 幂等）。
	closeMu   sync.Mutex
	closeFns  []func() error
	closeOnce sync.Once
	closeErr  error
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
	// 两种装配方式只能选一种：否则 Setup 的返回值会悄悄覆盖 Handlers，难以排查。
	if bp.Handlers != nil && bp.Setup != nil {
		return nil, fmt.Errorf("step validate: Blueprint.Handlers 与 Blueprint.Setup 互斥 -> Hint: 需要 rt（Egress/ClientConn）时只写 Setup，其余只写 Handlers")
	}

	logger := bp.Logger
	if logger == nil {
		logger = newDefaultLogger(cfg.Log.Level)
	}
	periodic := map[uint32]time.Duration{}
	if pr, ok := bp.Protocol.(interface {
		Periodic() map[uint32]time.Duration
	}); ok {
		periodic = pr.Periodic()
	}
	oneway := map[uint32]bool{}
	if m, ok := bp.Protocol.(interface {
		Meta() map[uint32]interaction.CommandMeta
	}); ok {
		for cmd, cm := range m.Meta() {
			if cm.NoReply {
				oneway[cmd] = true
			}
		}
	}
	// 观测只有一种接法：Hook。业务订阅者（bp.Hook）排在最前，
	// 之后是本进程内的订阅者（Runtime.Subscribe / 观测端点），最后是默认日志 Hook。
	// feed 必须早于 pipeline/egress 构造，否则入站帧会绕过订阅者直达日志。
	inner := bp.Hook
	if inner == nil {
		inner = NewSlogHook(logger, periodic, oneway)
	}
	feed := newFrameFeed(inner)
	hook := interaction.Hook(feed)

	// ② build-transport：协议声明优先，运行时配置只做可选覆盖
	framing := cfg.Protocol.Framing
	if f, ok := bp.Protocol.(interface{ Framing() string }); ok {
		if framing != "" && framing != f.Framing() {
			return nil, fmt.Errorf("step validate: framing %q in config != %q declared by protocol", framing, f.Framing())
		}
		framing = f.Framing()
	}
	// 线格式：调用方显式提供时优先，否则按 framing 取内置实现。
	wf := bp.Wire
	if wf == nil {
		var err error
		wf, err = wire.Framing(framing)
		if err != nil {
			return nil, fmt.Errorf("step build-transport: %w", err)
		}
	}

	// ③ build-scheduler（入站分发在 Runtime 就绪后再挂：Setup 需要 rt）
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
		wire:      wf,
		pipes:     make(map[uint32]*interaction.Pipeline, len(bp.Handlers)),
		sched:     sched,
		eg:        interaction.NewEgress(bp.Protocol, time.Duration(cfg.Protocol.Timeout)*time.Second, interaction.RetryPolicy{}, hook),
		log:       logger,
		bp:        bp,
		reg:       session.NewPeerRegistry(),
		done:      make(chan struct{}),
	}
	// 每个服务一个日志器：service 名进每条记录，分组默认同名。
	// 用户可通过 Blueprint.Log 注入自己的 Sink（见 log.Logger）。
	r.plog = bp.Log
	if r.plog == nil {
		r.plog = log.New(cfg.Service.Name, log.WithLevel(log.Info))
	}
	r.unobserve = observe.Register(observe.LogHook(r.plog, observe.LogOptions{Slow: 200 * time.Millisecond}))

	r.feed = feed
	r.hook = hook
	// 程序化构造的 Config 可能绕过 Parse 的校验；没有 addr 就不起端点。
	if cfg.UI.Enabled && cfg.UI.Addr != "" {
		r.observe = &observeServer{
			status: func() ObserveStatus { return describe(r) },
			state:  func() any { return describe(r) },
			info:   func() RunInfo { return r.Run() },
		}
		// 观测端点自己消费同一份事件流，外部进程才能看到帧。
		r.feed.add(r.observe)
	}

	// ④ 入站分发表：先给 rt（Setup 需要 Egress/ClientConn），再挂表。
	handlers := bp.Handlers
	if bp.Setup != nil {
		hs, setupErr := bp.Setup(r)
		if setupErr != nil {
			// Setup 可能已经启动了后台任务、打开了资源，交给 OnClose 回收。
			_ = r.runCloseHooks()
			return nil, fmt.Errorf("step setup: %w", setupErr)
		}
		handlers = hs
	}
	if err := r.addHandlers(handlers); err != nil {
		_ = r.runCloseHooks()
		return nil, fmt.Errorf("step build-pipeline: %w", err)
	}

	// ⑤ banner 在 Start 时打印：此时入站处理表已注册完毕，命令数才准确。
	return r, nil
}

// addHandlers 把命令号分发表挂到运行时。
func (r *Runtime) addHandlers(hs map[uint32]interaction.Handler) error {
	for cmd, h := range hs {
		if h == nil {
			return fmt.Errorf("nil handler for 0x%02X", cmd)
		}
		if _, dup := r.pipes[cmd]; dup {
			return fmt.Errorf("duplicate handler for 0x%02X", cmd)
		}
		r.pipes[cmd] = interaction.NewPipeline(r.protocol, h, r.bp.Middleware, r.hook)
	}
	return nil
}

// describe 描述运行时的静态状态。
func describe(r *Runtime) ObserveStatus {
	return ObserveStatus{
		App:     r.cfg.Service.Name,
		Role:    r.cfg.Service.Role,
		Addr:    r.cfg.Service.Addr,
		PeerNum: r.reg.Len(),
		Devices: r.reg.Devices(),
	}
}

func (r *Runtime) banner() {
	r.mu.RLock()
	registered := len(r.pipes)
	r.mu.RUnlock()
	cmds := registered
	if cmds == 0 {
		cmds = len(r.bp.Handlers)
	}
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
		"steps", steps,
	)
}

// RegisterTasks 在 Start 之前追加周期任务。
// 用于先 Build 拿到 Runtime（从而拿到 Egress / ClientConn），再构造依赖它的任务。
func (r *Runtime) RegisterTasks(ts ...interaction.Task) error {
	for _, t := range ts {
		if err := r.sched.Add(t); err != nil {
			return fmt.Errorf("step register-tasks: %w", err)
		}
	}
	return nil
}

// RegisterHandlers 在 Start 之前追加入站处理，key 为请求命令号。
// 与 Blueprint.Handlers 等价，供「先 Build 后装配」的调用顺序使用。
func (r *Runtime) RegisterHandlers(hs map[uint32]interaction.Handler) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := r.addHandlers(hs); err != nil {
		return fmt.Errorf("step register-handlers: %w", err)
	}
	return nil
}

// OnClose 注册运行时关闭钩子，Shutdown 时按注册的逆序执行。
//
// 典型用法：Setup 里拉起的后台任务（下载器、上报循环、DB）在这里收尾，
// 不必再让 gen/boot 额外调用 SetStop / Close 之类的方法。
// 钩子里的错误会被收集，但不会阻断后续钩子与连接关闭。
func (r *Runtime) OnClose(fn func() error) {
	if fn == nil {
		return
	}
	r.closeMu.Lock()
	r.closeFns = append(r.closeFns, fn)
	r.closeMu.Unlock()
}

// runCloseHooks 逆序执行关闭钩子；重复调用只执行一次。
func (r *Runtime) runCloseHooks() error {
	r.closeOnce.Do(func() {
		r.closeMu.Lock()
		fns := make([]func() error, len(r.closeFns))
		copy(fns, r.closeFns)
		r.closeMu.Unlock()

		for i := len(fns) - 1; i >= 0; i-- {
			if err := fns[i](); err != nil && r.closeErr == nil {
				r.closeErr = err
			}
		}
	})
	return r.closeErr
}

// Start 是唯一的网络副作用点。
func (r *Runtime) Start(ctx context.Context) error {
	build := func(p *session.Peer) map[uint32]session.HandlerFunc {
		if r.bp.SetupPeer != nil {
			r.bp.SetupPeer(p)
		}
		// 错误应答钩子与处理结果日志（默认都不启用）。
		//
		// 声明了 bind 的服务自动挂 LoginErrorResponder：登录身份被拒时
		// 必须把原因回给客户端，否则客户端只看到连接消失（peer offline）。
		// 业务显式配置的 ErrorResponder 优先。
		if r.bp.ErrorResponder != nil {
			p.SetErrorResponder(r.bp.ErrorResponder)
		} else if r.bp.LoginBind != nil || currentLoginReject() != nil {
			p.SetErrorResponder(LoginErrorResponder)
		}
		// 注入编码器：session 层不 import protobuf，编码由本层提供。
		p.SetReplyEncoder(func(cmd uint32, msg any) ([]byte, error) {
			m, ok := msg.(proto.Message)
			if !ok {
				return nil, fmt.Errorf("assembly: reply is not a proto.Message")
			}
			return r.protocol.Encode(cmd, m)
		})
		p.SetServeObserver(func(res session.ServeResult) {
			attrs := []any{
				"dir", "in", "cmd", fmt.Sprintf("0x%02X", res.Cmd),
				"seq", res.Seq, "client_id", res.ClientID,
				"outcome", res.Outcome, "reply_sent", res.ReplySent,
			}
			if res.Err != "" {
				attrs = append(attrs, "err", res.Err)
			}
			r.log.Info("serve", attrs...)
		})
		// 入站应答不经过 pipeline，这里补观测事件。
		p.SetObserver(func(f session.Frame) {
			var body proto.Message
			if msg, err := r.protocol.Decode(f.Cmd, f.Payload); err == nil {
				body = msg
			}
			r.hook.OnFrame(interaction.Event{
				Dir: "in", Cmd: f.Cmd, ClientID: f.ClientID,
				Msg: interaction.MessageName(body), Body: body,
			})
		})
		// 连接级上下文：断线或运行时关闭时取消。
		//
		// 入站请求的 ctx 挂在这里，业务把 ctx 交给 goroutine（OTA 下载、
		// 进度上报）后，靠 ctx.Done() 就能感知连接消失，而不只是等 Send 报错。
		peerCtx, peerCancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-p.Done():
			case <-r.done:
			}
			peerCancel()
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
				// 登录前只放行登录帧：身份没登记就做业务，等于在无法寻址的
				// 连接上执行，回包与定向推送都会失败。声明 bind 的服务端默认开启。
				if r.bp.RequireLogin && f.Cmd != r.bp.LoginCmd && p.ClientID() == "" {
					err := fmt.Errorf("%w: 命令 0x%02X 在登录前被拒绝 -> Hint: 连接建立后先发登录帧（cmd 0x%02X）",
						ErrRequireLogin, f.Cmd, r.bp.LoginCmd)
					r.log.Warn("pre-login frame rejected", "cmd", fmt.Sprintf("0x%02X", f.Cmd), "err", err)
					return nil, session.Fatal(err)
				}
				// 每帧一个 trace id：同一次请求里的 DB / 缓存 / 代理日志共享它。
				// 上游已带 trace 时沿用；否则以连接级 ctx 为父，保证断线可取消。
				base := parent
				if trace.From(base) == "" {
					base = peerCtx
				}
				reqCtx, traceID := trace.Ensure(base)
				// 关联号在 L3 是字符串（可能为空），观测面用 uint64：
				// 解析失败按 0 处理，仅影响日志，不参与配对。
				seqNo, _ := strconv.ParseUint(f.Seq, 10, 64)
				c := interaction.NewContext(reqCtx, p, f.ClientID, f.Cmd, seqNo, f.Payload)
				// 把调度器挂到上下文：业务可在 handler 内调整周期任务频率。
				c.Base = interaction.WithScheduler(c.Base, r.sched)
				// handler 返回错误不代表没有应答：业务可以用
				// (&pb.Res{Ok:false}, err) 表达「带失败标记的应答」。
				// 因此只要已经编码出 ReplyRaw，就必须把它交给会话层发送。
				serveErr := pipe.Serve(c)
				// 入站请求的观测：trace + 命令 + 耗时 + 结果。
				// 默认 DEBUG，只有慢请求或出错才由 Hook 升级。
				if observe.Active() {
					observe.Emit(observe.Op{
						Component: "session",
						Name:      "handle",
						TraceID:   traceID,
						Duration:  time.Since(start),
						Err:       serveErr,
						Level:     log.Debug,
						Slow:      200 * time.Millisecond,
						Fields: []log.Field{
							log.Str("cmd", fmt.Sprintf("0x%02X", f.Cmd)),
							log.Str("client_id", p.ClientID()),
							log.Uint64("seq", seqNo),
						},
					})
				}
				// 用 nil 判断「没有编码出应答」，不能用 len==0：
				// bool-only 应答的失败态正好是「编码成功但零字节」。
				if serveErr != nil && c.ReplyRaw == nil {
					return nil, serveErr
				}
				if cmd == r.bp.LoginCmd && c.Err == nil {
					// 身份来源优先级：入站帧（可读信封） > 业务消息字段。
					var key string
					if r.bp.LoginKeyFrame != nil {
						key = r.bp.LoginKeyFrame(f)
					} else if r.bp.LoginKey != nil && c.Req != nil {
						key = r.bp.LoginKey(c.Req)
					}
					// 防呆：身份缺失或非法时登录失败，绝不静默跳过绑定。
					//
					// 静默跳过会让这台连接「看似在线、实则无法寻址」：
					// 服务端 Session.SendNoReply(id, ...) 永远返回 ErrOffline，
					// 而客户端以为登录成功，两边都没有任何报错。
					if err := r.bindPeer(p, key); err != nil {
						r.log.Warn("login rejected", "cmd", fmt.Sprintf("0x%02X", f.Cmd), "err", err)
						// 不在处理器里关连接：那里的连接仍然可写。
						//
						// 处理器返回 error 后，会话层才走关闭流程——它先把
						// ErrorResponder 构造的失败应答写出去，再关闭连接。
						// 提前 Close 会让客户端只看到连接消失，收不到拒绝原因。
						// Fatal 让会话层回包后再关闭，客户端能立刻拿到失败原因。
						return nil, session.Fatal(err)
					}
				}
				if c.Replied {
					if replyCmd, ok := r.protocol.ReplyOf(f.Cmd); ok {
						var body proto.Message
						if msg, err := r.protocol.Decode(replyCmd, c.ReplyRaw); err == nil {
							body = msg
						}
						r.hook.OnFrame(interaction.Event{
							Dir: "out", Cmd: replyCmd, ClientID: p.ClientID(),
							Msg: interaction.MessageName(body), Body: body, Dur: time.Since(start),
						})
					}
				}
				return c.ReplyRaw, serveErr
			}
		}
		return m
	}

	r.banner()

	switch r.cfg.Service.Role {
	case "server":
		srv, err := session.ListenWith(r.reg, r.transport, r.cfg.Service.Addr, r.wire, r.protocol, build)
		if err != nil {
			return fmt.Errorf("step start: %w", err)
		}
		r.srv = srv
		r.sched.Start()
		r.sched.Pause() // 登录成功前不跑定时任务
		r.log.Info("listen", "addr", srv.Addr(), "role", "server")
		if r.bp.OnListen != nil {
			r.bp.OnListen(srv.Addr())
		}
	case "client":
		peer, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wire, r.protocol, r.cfg.Service.ClientID, build)
		if err != nil {
			// 配置了重连时，首次拨号失败不是致命错误：
			// 记录告警后交给重连循环持续退避，直到对端就绪或 ctx 取消。
			if r.cfg.Service.ReconnectEvery <= 0 {
				return fmt.Errorf("step start: %w", err)
			}
			r.log.Warn("dial failed, will retry", "addr", r.cfg.Service.Addr, "err", err)
		} else {
			r.mu.Lock()
			r.peer = peer
			r.mu.Unlock()
			r.log.Info("dial", "addr", r.cfg.Service.Addr, "role", "client", "client_id", r.cfg.Service.ClientID)
		}
		r.sched.Start()
		// 未完成登录前不跑周期任务；有 OnReconnect（即需要登录）时先暂停，
		// 由 OnReconnect 在重新登录成功后恢复。
		if r.bp.OnReconnect != nil {
			r.sched.Pause()
		}
		// 客户端启用租约时必须有重连：租约到期会关闭连接，
		// 没有重连循环就再也不会重新登录。
		if r.bp.Lease > 0 && r.cfg.Service.ReconnectEvery <= 0 {
			r.cfg.Service.ReconnectEvery = r.bp.Lease
			r.log.Warn("lease enabled without reconnect, auto reconnect", "interval", r.cfg.Service.ReconnectEvery.String())
		}
		if r.cfg.Service.ReconnectEvery > 0 {
			go r.reconnectLoop(ctx, build)
		}
	default:
		return fmt.Errorf("step start: unsupported role %q", r.cfg.Service.Role)
	}
	if r.observe != nil {
		if err := r.observe.start(r.cfg.UI.Addr, r.log); err != nil {
			return err
		}
	}
	// 进程重启后先扫一次：此时可能还没连上，业务可以只恢复本地状态。
	_, _, _ = r.TryResumeJobs(ctx, "")
	if r.bp.Lease > 0 {
		go r.sweepLease(ctx, r.bp.Lease)
	}
	return nil
}

// sweepLease 周期性回收空闲超出租约的连接。
func (r *Runtime) sweepLease(ctx context.Context, lease time.Duration) {
	interval := lease / 3
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.done:
			return
		case now := <-t.C:
			for _, p := range r.peers() {
				idle := p.Idle()
				if idle <= 0 || idle < lease {
					continue
				}
				r.log.Warn("lease expired", "client_id", p.ClientID(), "idle", idle.String())
				_ = p.CloseWithReason("lease")
			}
			_ = now
		}
	}
}

// peers 返回当前全部连接（服务端注册表 + 客户端单连接）。
func (r *Runtime) peers() []*session.Peer {
	var out []*session.Peer
	if r.srv != nil {
		out = append(out, r.reg.All()...)
	}
	r.mu.RLock()
	if r.peer != nil {
		out = append(out, r.peer)
	}
	r.mu.RUnlock()
	return out
}

func (r *Runtime) onLogin(p *session.Peer, device string) {
	r.log.Info("online", "client_id", device)

	if r.cfg.Service.Role == "client" {
		// 客户端「连接建立」不等于「登录成功」：
		// 有登录路由时，真正的身份确立发生在收到 LoginAns，
		// 由生成的 onReply 里 Resume + OnLogin（避免重复触发与提前计时）。
		// 没有登录路由的客户端，生成器在 Start 之后自己触发一次。
		return
	}

	// 服务端：首次设备登录解除调度暂停；后续设备登录不能再 Resume，
	// 否则会不断重置服务端自己的周期任务计时，设备一多就永不触发。
	if r.sched.Paused() {
		r.sched.Resume()
	}
	if r.bp.OnOnline != nil {
		r.bp.OnOnline(device)
	}
	// 登录成功后再扫一次：这次带上身份，能激活需要下发的任务。
	//
	// 必须异步：Load 要读盘，跑在 serve 热路径上会阻塞该连接的消息处理；
	// 服务端还会按设备逐次触发，同步执行会放大成 I/O 风暴。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, _, err := r.TryResumeJobs(ctx, device); err != nil && !errors.Is(err, interaction.ErrResumeInFlight) {
			r.log.Warn("job resume failed", "err", err, "client_id", device)
		}
	}()
}

func (r *Runtime) onDisconnect(p *session.Peer) {
	r.sched.Pause() // 断线期间不触发周期任务
	device := p.ClientID()
	reason := p.Reason()
	if reason == "" {
		reason = "eof"
	}
	// 面板类订阅者需要立刻知道设备离线；核心只暴露事件，不持有面板状态。
	r.feed.emitLeave(device)
	r.log.Info("offline", "client_id", device, "reason", reason)
	if device != "" && r.bp.OnOffline != nil {
		r.bp.OnOffline(device)
	}
	if device != "" && r.bp.OnOfflineReason != nil {
		r.bp.OnOfflineReason(device, reason)
	}
}

// Shutdown 有序关闭：停止接收 → 等待在途 → 停止调度 → 跑关闭钩子 → 关闭连接。
//
// 关闭钩子排在连接关闭之前：业务可以趁连接还在，把最后一批通知发出去。
func (r *Runtime) Shutdown(ctx context.Context) error {
	defer func() {
		if r.unobserve != nil {
			r.unobserve()
		}
	}()
	// 先取消全部连接级上下文：业务长任务（OTA 下载、进度上报）在此之前拿到
	// 通知就能收尾，而不是等连接被硬关。
	r.doneOnce.Do(func() { close(r.done) })
	if r.observe != nil {
		r.observe.close(ctx)
	}
	if r.srv != nil {
		_ = r.srv.StopAccept()
		if err := r.srv.Drain(ctx); err != nil {
			_ = r.srv.CloseAll()
			return err
		}
	}
	r.sched.Stop()
	hookErr := r.runCloseHooks()
	if r.srv != nil {
		if err := r.srv.CloseAll(); err != nil {
			return err
		}
		return hookErr
	}
	if r.peer != nil {
		if err := r.peer.Close(); err != nil {
			return err
		}
		return hookErr
	}
	return hookErr
}

// SetJobs 注册可持久化任务运行器。
//
// 注册后框架会自动在两个时机各扫一次：
//   - Start 完成后（进程重启场景）；
//   - 登录/重连成功（onLogin）后（断线恢复场景）。
func (r *Runtime) SetJobs(runner *interaction.JobRunner) {
	r.mu.Lock()
	r.jobs = runner
	r.mu.Unlock()
}

// TryResumeJobs 立即扫描一次持久化任务。
//
// 一般不需要手动调用：框架已在启动与登录时各扫一次。
// 业务在主动推进后想立即重试剩余任务时可以调。
func (r *Runtime) TryResumeJobs(ctx context.Context, owner string) (done, pending int, err error) {
	r.mu.RLock()
	runner := r.jobs
	r.mu.RUnlock()
	if runner == nil {
		return 0, 0, nil
	}
	done, pending, err = runner.TryResume(ctx, owner)
	if err != nil {
		r.log.Warn("job resume failed", "err", err)
		return
	}
	if done+pending > 0 {
		r.log.Info("job resume", "done", done, "pending", pending)
	}
	return
}

// ClientID 返回本端当前使用的客户端身份；服务端没有这个概念，返回空串。
func (r *Runtime) ClientID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cfg.Service.Role != "client" {
		return ""
	}
	return r.cfg.Service.ClientID
}

// SetClientID 更新本端身份，下一次重连生效。
//
// 用于板级配置热重载后终端号变化的场景：先更新身份，再调用 Invalidate
// 触发重连，新连接会以新身份登录。
func (r *Runtime) SetClientID(id string) error {
	if r.cfg.Service.Role != "client" {
		return fmt.Errorf(
			"[prism/assembly:identity] 仅客户端可设置身份（当前 role=%q）-> Hint: server 端身份由对端登录确定", r.cfg.Service.Role)
	}
	if id == "" {
		return fmt.Errorf(
			"[prism/assembly:identity] 身份不能为空 -> Hint: 传入非空 client_id")
	}
	r.mu.Lock()
	r.cfg.Service.ClientID = id
	r.mu.Unlock()
	return nil
}

// Invalidate 主动作废当前客户端会话。
//
// 语义：关闭现有连接（触发 OnOffline 与周期任务暂停），
// 但保留重连循环——重拨并重新登录成功后照常触发 OnOnline 并恢复周期任务。
//
// 典型用途：OTA 安装后需要「会话代号 +1」再按序补报，
// 必须由业务主动断开，而不是等待对端自然断开。
func (r *Runtime) Invalidate(ctx context.Context) error {
	if r.cfg.Service.Role != "client" {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 仅客户端可作废会话（当前 role=%q）-> Hint: server 端由对端断开驱动", r.cfg.Service.Role)
	}
	r.mu.RLock()
	p := r.peer
	r.mu.RUnlock()
	if p == nil {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 当前没有活动会话 -> Hint: 连接尚未建立或已在重连中")
	}
	if err := p.Close(); err != nil {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 关闭会话失败: %w -> Hint: 连接可能已失效，等待重连循环恢复", err)
	}
	return nil
}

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

// Devices 返回当前已登录设备的身份快照（有序）。
//
// 服务端做「按身份下发」时必须先知道有哪些设备：这里给的就是注册表的
// 一致性快照，业务拿它遍历，再用 Session.Send(clientID, ...) 定向发送。
// 客户端没有注册表，返回 nil。
func (r *Runtime) Devices() []string {
	ids := r.reg.Devices()
	sort.Strings(ids)
	return ids
}

// IsOnline 报告某设备身份当前是否有活跃连接。
func (r *Runtime) IsOnline(clientID string) bool {
	if clientID == "" {
		return false
	}
	p, ok := r.reg.To(clientID)
	if !ok {
		return false
	}
	select {
	case <-p.Done():
		return false
	default:
		return true
	}
}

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

// newDefaultLogger 是 bp.Logger 缺省时的日志：JSON 一行一条，直接进采集链路。
// 生成工程自己会传 logger，这里只服务程序化装配。
func newDefaultLogger(level string) *slog.Logger {
	return newJSONLogger(os.Stdout, level)
}

// newJSONLogger 是默认日志的实际构造，抽出来便于测试捕获输出。
func newJSONLogger(w io.Writer, level string) *slog.Logger {
	return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: parseLevel(level)}))
}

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

// reconnectLoop 在连接断开后按退避重拨；成功后回调业务重新登录。
func (r *Runtime) reconnectLoop(ctx context.Context, build func(*session.Peer) map[uint32]session.HandlerFunc) {
	backoff := r.cfg.Service.ReconnectEvery
	base := backoff
	for {
		r.mu.RLock()
		p := r.peer
		r.mu.RUnlock()
		if p != nil {
			select {
			case <-ctx.Done():
				return
			case <-p.Done():
			}
			// 断连：补齐离线回调与调度暂停，语义与首连断开一致。
			r.onDisconnect(p)
			r.log.Warn("disconnect", "client_id", p.ClientID(), "retry_in", backoff.String())
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			// 每次重连都读最新身份：SetClientID 后经 Invalidate 重连即生效。
			r.mu.RLock()
			clientID := r.cfg.Service.ClientID
			r.mu.RUnlock()
			np, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wire, r.protocol, clientID, build)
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
				if err := r.bp.OnReconnect(ctx, np); err != nil {
					// 重新登录失败：保持周期任务暂停，丢弃这次连接继续退避重连。
					r.log.Warn("relogin failed", "err", err, "next_in", backoff.String())
					_ = np.Close()
					continue
				}
			}
			// 重连（含重新登录）完成：与首连登录成功走同一条上线路径，
			// 保证业务在重连后仍能收到 OnOnline 并恢复周期任务。
			r.onLogin(np, np.ClientID())
			break
		}
	}
}

// dynConn 是指向「当前活跃连接」的稳定视图。
//
// Service 在整个进程生命周期内只创建一次；断线重连后视图自动指向新连接，
// 调用方无需重建。离线时 Call / Send 返回 session.ErrOffline。
type dynConn struct {
	r        *Runtime
	clientID string // 配置的静态身份，离线时兜底
}

// Conn 是出站连接的稳定视图，与 interaction.Conn 接口一致。
type Conn = interaction.Conn

var _ Conn = dynConn{}

// Call 把调用转发给当前活跃连接（关联号由该连接分配）。
func (d dynConn) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	p := d.r.currentPeer()
	if p == nil {
		return nil, session.ErrOffline
	}
	return p.Call(ctx, cmd, payload)
}

// Send 把单向帧转发给当前活跃连接。
func (d dynConn) Send(cmd uint32, payload []byte) error {
	p := d.r.currentPeer()
	if p == nil {
		return session.ErrOffline
	}
	return p.Send(cmd, payload)
}

// Codec 返回当前连接的线格式实例；离线时返回 nil。
//
// 供 L4 在密钥协商后更新连接级编解码状态（如设置 AES key）。
func (d dynConn) Codec() wire.Codec {
	if p := d.r.currentPeer(); p != nil {
		return p.Codec()
	}
	return nil
}

// ClientID 优先返回活跃连接的身份，离线时回退到配置值。
func (d dynConn) ClientID() string {
	if p := d.r.currentPeer(); p != nil {
		if id := p.ClientID(); id != "" {
			return id
		}
	}
	return d.clientID
}

// currentPeer 读取当前活跃连接，可能在返回后立即失效，调用方需容忍发送失败。
func (r *Runtime) currentPeer() *session.Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.peer == nil {
		return nil
	}
	select {
	case <-r.peer.Done():
		return nil
	default:
	}
	return r.peer
}

// ClientConn 返回客户端的动态连接视图，进程内创建一次即可长期复用。
func (r *Runtime) ClientConn() Conn { return dynConn{r: r, clientID: r.cfg.Service.ClientID} }

// PeerConn 返回服务端到指定设备的动态连接视图；设备离线时返回 ErrOffline。
func (r *Runtime) PeerConn(clientID string) Conn { return peerConn{r: r, clientID: clientID} }

// peerConn 是按身份定位连接的动态视图。
type peerConn struct {
	r        *Runtime
	clientID string
}

func (p peerConn) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return nil, session.ErrOffline
	}
	return peer.Call(ctx, cmd, payload)
}

func (p peerConn) Send(cmd uint32, payload []byte) error {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return session.ErrOffline
	}
	return peer.Send(cmd, payload)
}

func (p peerConn) ClientID() string { return p.clientID }

// Sender 是与本端连接绑定的出站发送器。
//
// 它把「用哪个连接、怎么编码、怎么关联应答」都收在框架里，业务模块只需要
// 关心命令号与消息：internal/ 下的自研模块因此不必持有 *assembly.Runtime，
// 也不会因为拿不到 Conn 而写出 nil 判断。
//
// 客户端用自身连接；服务端请改用 Router()（按设备定向或广播），
// 这里的 Sender 面向「单连接」的客户端场景——服务端调用会一直返回 ErrOffline。
type Sender = interaction.Sender

// Sender 返回绑定本端连接的发送器，进程内创建一次即可长期复用。
//
// 断线期间调用返回 session.ErrOffline，重连后自动指回新连接。
func (r *Runtime) Sender() Sender { return sender{rt: r} }

// sender 是 Sender 的默认实现。
type sender struct{ rt *Runtime }

// Send 实现 Sender。
func (s sender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	return s.rt.eg.Send(ctx, s.rt.ClientConn(), cmd, req)
}

// Call 实现 Sender。
func (s sender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	return s.rt.eg.Call(ctx, s.rt.ClientConn(), cmd, req, resp)
}

// Router 是服务端按设备定位的出站能力。
//
// 客户端只有一条连接，用 Sender 就够；服务端面对 N 台设备，
// 必须显式选择目标，所以单独一个形状，避免把「发给谁」藏进隐式状态。
type Router = interaction.Router

// Router 返回服务端出站路由器。
//
// 仅服务端有意义：客户端请用 Sender()。
func (r *Runtime) Router() Router { return router{rt: r} }

type router struct{ rt *Runtime }

// To 实现 Router。
func (rt router) To(clientID string) Sender { return peerSender{rt: rt.rt, clientID: clientID} }

// Broadcast 实现 Router。
func (rt router) Broadcast() Sender { return broadcastSender{rt: rt.rt} }

// peerSender 把发送定向到一台设备。
type peerSender struct {
	rt       *Runtime
	clientID string
}

// Send 实现 Sender。
func (p peerSender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	return p.rt.eg.Send(ctx, p.rt.PeerConn(p.clientID), cmd, req)
}

// Call 实现 Sender。
func (p peerSender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	return p.rt.eg.Call(ctx, p.rt.PeerConn(p.clientID), cmd, req, resp)
}

// broadcastSender 向全部在线设备发送；单台失败不影响其它设备。
type broadcastSender struct{ rt *Runtime }

// Send 实现 Sender。
func (b broadcastSender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	var firstErr error
	for _, peer := range b.rt.Peers() {
		if err := b.rt.eg.Send(ctx, peer, cmd, req); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Call 实现 Sender：广播不等待应答，语义上等同 Send。
func (b broadcastSender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	var firstErr error
	for _, peer := range b.rt.Peers() {
		if err := b.rt.eg.Call(ctx, peer, cmd, req, resp); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
