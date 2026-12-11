package assembly

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/observe"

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
// 不必再让 app/boot 额外调用 SetStop / Close 之类的方法。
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
