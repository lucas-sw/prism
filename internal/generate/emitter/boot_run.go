package emitter

import (
	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件生成 internal/boot/<service>/z_run.go。
//
// 目标是「既能直接 Run，也能拿到句柄自己管生命周期」：
//
//	Run(ctx, logger)                       —— 一次性脚本式启动（行为与旧版一致）
//	s, err := New(logger)                  —— 只装配，不启动
//	err = s.Start(ctx)                     —— 才产生网络副作用
//	s.API.Method(ctx, ...) / s.Handler.X   —— 进程内直接调用
//	err = s.Shutdown(ctx)                  —— 幂等关闭
//
// 关键约束：New/NewWithConfig 只做 assembly.Build 与依赖装配；
// Listen/Dial 只能由 Start 触发（httpproxy 例外，它仍在 Setup 里启动，
// 属于历史行为，见文档说明）。

// runGen 承载一次 run.go 生成所需的上下文与条件开关。
type runGen struct {
	g   *codegen.GoFile
	p   *ir.Project
	svc ir.Service

	svcPkg   string
	cachePkg string
	dbPkg    string
	fpPkg    string
	fpExtPkg string
	asm      string
	inter    string
	pnet     string

	// needReconnect：客户端有一次性任务时，断线重拨后需要重新登录。
	needReconnect bool
	// canRetryLogin：首次登录失败是否交给重连循环（取决于 reconnect）。
	canRetryLogin bool
	// public：是否有 public 路由（决定 API 字段与 facade 注入）。
	public bool
	// serverWaitBind：服务端有 bind 时，周期任务要等第一台设备登录后再放开。
	serverWaitBind bool
}

// emitRunFile 生成完整的 run.go。
func (e BootEmitter) emitRunFile(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("boot")
	r := &runGen{
		g:              g,
		p:              p,
		svc:            svc,
		svcPkg:         g.Use(p.Module + "/services/" + svc.Name + "/handler"),
		asm:            g.Use("github.com/lucas-sw/prism/pkg/assembly"),
		inter:          g.Use("github.com/lucas-sw/prism/pkg/interaction"),
		pnet:           g.UseAs("github.com/lucas-sw/prism/pkg/net", "pnet"),
		needReconnect:  svc.Role == ir.RoleClient && len(svc.OnceRoutes()) > 0,
		canRetryLogin:  svc.Role == ir.RoleClient && svc.Reconnect > 0,
		public:         serviceHasPublic(p, svc.Name),
		serverWaitBind: svc.Role == ir.RoleServer && svc.HasBind(),
	}
	// 每个工具一个包：声明了才 import。
	if svc.Cache.Enabled {
		r.cachePkg = g.Use(p.Module + "/services/" + svc.Name + "/cache")
	}
	if svc.DB.Enabled || len(p.SQL[svc.Name]) > 0 {
		r.dbPkg = g.Use(p.Module + "/services/" + svc.Name + "/db")
	}
	if svc.HTTPProxy.Enabled {
		r.fpPkg = g.Use(p.Module + "/services/" + svc.Name + "/httpproxy")
		r.fpExtPkg = g.UseAs("github.com/lucas-sw/prism/pkg/httpproxy", "prismhttpproxy")
	}
	g.Use("context")
	g.Use("fmt")
	g.Use("log/slog")
	g.Use("sync")
	g.Use("time")
	if r.needReconnect {
		g.Use("github.com/lucas-sw/prism/pkg/session")
	}

	r.packageVars()
	r.serviceType()
	r.constructors()
	r.runMethod()
	r.stopMethod()
	r.run()
	r.plumbing()

	return g.Bytes()
}

// packageVars 生成包级 Runtime / Proto / Ready。
//
// 这些入口保持原样：观测工具与 launcher 继续依赖它们。
func (r *runGen) packageVars() {
	g := r.g
	g.L("// Runtime 是本服务当前运行时的包级入口（Run 或 New 成功后可用）。")
	g.L("//")
	g.L("// 供控制台 / 观测工具（如 prismtt）订阅帧、手动发帧；")
	g.L("// Shutdown 后置回 nil。业务代码优先用 Service 句柄。")
	g.L("var Runtime *%s.Runtime", r.asm)
	g.L("")
	g.L("// Protocol 暴露本服务的协议实现，工具据此编解码。")
	g.L("var Proto = Protocol{}")
	g.L("")
	if r.svc.Role == ir.RoleServer {
		g.L("// ready 在监听成功后关闭：pkg/launcher 据此先起 server、再起依赖它的 client。")
		g.L("var (")
		g.L("\treadyOnce sync.Once")
		g.L("\treadyCh   = make(chan struct{})")
		g.L(")")
		g.L("")
		g.L("// Ready 返回就绪信号：监听成功后关闭。")
		g.L("func Ready() <-chan struct{} { return readyCh }")
	} else {
		g.L("// Ready 只对监听端有意义；拨号端由重连循环自己兜底。")
		g.L("func Ready() <-chan struct{} { return nil }")
	}
	g.L("")
}

// serviceType 生成 Service 句柄类型。
func (r *runGen) serviceType() {
	g := r.g
	g.L("// Service 是本服务的进程内句柄：持有运行时、业务 Handler 与对外 API。")
	g.L("//")
	g.L("// 对外只有两个方法：Run 阻塞运行，Stop 幂等停止。")
	g.L("// 适合在 dcps 这类宿主进程里内嵌服务：New 构造后即可长期持有。")
	g.L("type Service struct {")
	g.L("\tRuntime *%s.Runtime", r.asm)
	g.L("\tHandler *%s.Handler", r.svcPkg)
	if r.public {
		g.L("\tAPI     *%s.API", r.apiPkg())
	}
	g.L("")
	g.L("\tlogger  *slog.Logger")
	g.L("\trunOnce func(context.Context) error")
	g.L("")
	g.L("\tmu       sync.Mutex")
	g.L("\trunning  bool")
	g.L("\tstopOnce sync.Once")
	g.L("\tstopCh   chan struct{}")
	g.L("\tstopErr  error")
	g.L("}")
	g.L("")
	g.L("")
}

// apiPkg 返回 api 包的别名（仅 public 时调用）。
func (r *runGen) apiPkg() string {
	return r.g.Use(r.svc.Pkg(r.p.Module))
}

// constructors 生成 New：只装配，不启动。
func (r *runGen) constructors() {
	g := r.g
	svc := r.svc

	g.L("// New 按契约装配服务，返回可长期持有的句柄（不监听、不拨号）。")
	g.L("//")
	g.L("// 网络动作全部发生在 Run；例外：契约启用 [httpproxy] 时，")
	g.L("// 其 HTTP 监听仍在装配阶段启动（历史行为）。")
	g.L("func New(logger *slog.Logger) (*Service, error) {")
	addr := quote(svc.Addr)
	if svc.Role == ir.RoleClient {
		g.L("\treturn NewWithAddr(logger, %s)", addr)
		g.L("}")
		g.L("")
		g.L("// NewWithAddr 使用调用方解析的目标地址装配客户端，重连沿用同一地址。")
		g.L("func NewWithAddr(logger *slog.Logger, addr string) (*Service, error) {")
		addr = "addr"
	}

	g.L("\tcfg := %s.Config{", r.asm)
	g.L("\t\tService: %s.ServiceConfig{", r.asm)
	g.L("\t\t\tName: %s, Role: %s, Addr: %s, ClientID: %s,",
		quote(svc.Name), quote(string(svc.Role)), addr, quote(clientID(svc)))
	g.L("\t\t\tReconnectEvery: %d,", svc.Reconnect)
	g.L("\t\t},")
	g.L("\t\tProtocol: %s.ProtocolConfig{Framing: %s, Timeout: %d},",
		r.asm, quote(svc.Codec.Type), int(svc.Timeout.Seconds()))
	g.L("\t\tLog: %s.LogConfig{Level: \"info\"},", r.asm)
	g.L("\t}")
	g.L("")
	g.L("\tvar impl *%s.Handler", r.svcPkg)
	g.L("\tvar rt *%s.Runtime", r.asm)
	g.L("\tvar err error")
	g.L("")
	g.L("\t// runOnce 执行一次性任务（登录属于这里）：跑完才放开周期任务。")
	g.L("\trunOnce := func(base context.Context) error {")
	g.L("\t\tfor _, fn := range impl.Once() {")
	g.L("\t\t\tc := %s.NewContext(%s.WithScheduler(base, rt.Scheduler()), nil, \"\", 0, 0, nil)", r.inter, r.inter)
	g.L("\t\t\tif err := fn(c); err != nil {")
	g.L("\t\t\t\treturn err")
	g.L("\t\t\t}")
	g.L("\t\t}")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("")
	r.blueprint("bp")
	g.L("")
	g.L("\trt, err = %s.Build(cfg, bp)", r.asm)
	g.L("\tif err != nil {")
	g.L("\t\treturn nil, fmt.Errorf(%s, err)", quote("build "+svc.Name+": %w"))
	g.L("\t}")
	g.L("")
	g.L("\ts := &Service{")
	g.L("\t\tRuntime: rt,")
	g.L("\t\tHandler: impl,")
	g.L("\t\tlogger:  logger,")
	g.L("\t\trunOnce: runOnce,")
	g.L("\t\tstopCh:  make(chan struct{}),")
	g.L("\t}")
	if r.public {
		facade := g.UseAs(r.p.Module+"/app", facadeAlias(""))
		g.L("\t// 对外门面照旧注入：其他模块仍可经 %s.%s 调用。", facade, ir.GoIdent(svc.Name))
		g.L("\ts.API = %s.NewAPI(impl)", r.apiPkg())
		g.L("\t%s.%s = s.API", facade, ir.GoIdent(svc.Name))
	}
	g.L("\tRuntime = rt")
	g.L("\treturn s, nil")
	g.L("}")
	g.L("")
}

// blueprint 生成 Blueprint 及其 Setup / OnReconnect。
//
// varName 是生成的变量名（"bp"）；缩进按调用点决定。
func (r *runGen) blueprint(varName string) {
	g := r.g
	svc := r.svc
	g.L("\t%s := %s.Blueprint{", varName, r.asm)
	g.L("\t\tProtocol:  Protocol{},")
	g.L("\t\tLogger:    logger,")
	g.L("\t\tTransport: transportFor(%s),", quote(svc.Scheme))
	if svc.Codec.Type == "custom" {
		// 私有帧格式：业务提供的工厂，每条连接创建独立实例。
		g.L("\t\tWire:      FrameWire(),")
	} else {
		wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
		if svc.Codec.Type == "cmd32" {
			g.L("\t\tWire:      %s.Cmd32,", wirePkg)
		} else {
			g.L("\t\tWire:      %s.Cmd16,", wirePkg)
		}
	}
	if svc.HasBind() && svc.Role == ir.RoleServer {
		g.L("\t\tLoginCmd:     LoginCmd,")
		g.L("\t\tLoginKey:     LoginKey,")
		g.L("\t\tRequireLogin: true,")
	}
	if svc.Role == ir.RoleServer {
		g.L("\t\tOnListen: func(string) { readyOnce.Do(func() { close(readyCh) }) },")
	}
	if svc.Lease > 0 {
		g.L("\t\tLease: %s,", durLit(svc.Lease))
	}
	g.L("\t}")
	g.L("\t// Setup 只做资源装配：每个工具各自一个单例文件，声明了才装配。")
	g.L("\t%s.Setup = func(rt *%s.Runtime) (map[uint32]%s.Handler, error) {", varName, r.asm, r.inter)
	if svc.Cache.Enabled {
		g.L("\t\t%s.Init(%s.Config{", r.cachePkg, r.cachePkg)
		if svc.Cache.Shards > 0 {
			g.L("\t\t\tShards: %d,", svc.Cache.Shards)
		}
		if svc.Cache.TTL > 0 {
			g.L("\t\t\tTTL: %s,", durLit(svc.Cache.TTL))
		}
		if svc.Cache.MaxEntries > 0 {
			g.L("\t\t\tMaxEntries: %d,", svc.Cache.MaxEntries)
		}
		g.L("\t\t})")
		g.L("\t\trt.OnClose(%s.Close)", r.cachePkg)
	}
	if svc.DB.Enabled || len(r.p.SQL[svc.Name]) > 0 {
		g.L("\t\tif err := %s.Init(%s.Config{", r.dbPkg, r.dbPkg)
		g.L("\t\t\tDSN: %s,", quote(dbDSN(svc)))
		if len(r.p.SQL[svc.Name]) > 0 {
			g.L("\t\t\tMigrate: true,")
		}
		g.L("\t\t}); err != nil {")
		g.L("\t\t\treturn nil, fmt.Errorf(%s, err)", quote("init db "+svc.Name+": %w"))
		g.L("\t\t}")
		g.L("\t\trt.OnClose(%s.Close)", r.dbPkg)
	}
	if svc.HTTPProxy.Enabled {
		r.httpProxy()
	}
	g.L("\t\timpl = %s.New(rt.Egress(), func() %s.Conn { return rt.ClientConn() })", r.svcPkg, r.inter)
	if svc.Role == ir.RoleServer {
		g.L("\t\timpl.SetClients(func(id string) %s.Conn { return rt.PeerConn(id) })", r.inter)
		g.L("\t\t// 设备清单：业务据此遍历已登录设备，再按 clientID 定向发送。")
		g.L("\t\t%s.SetDirectory(rt.Devices, rt.IsOnline)", r.svcPkg)
	}
	if needsTimer(svc) {
		g.L("\t\timpl.SetTimerSource(rt.Scheduler().SetInterval)")
	}
	g.L("\t\treturn impl.Handlers(), nil")
	g.L("\t}")
	if r.needReconnect {
		g.L("\t// 断线重拨后重新登录：一次性的 Login 先跑，周期任务再继续。")
		g.L("\t%s.OnReconnect = func(ctx context.Context, _ *session.Peer) error {", varName)
		g.L("\t\trt.Scheduler().Pause()")
		g.L("\t\tif err := runOnce(ctx); err != nil {")
		g.L("\t\t\treturn err")
		g.L("\t\t}")
		g.L("\t\trt.Scheduler().Resume()")
		g.L("\t\treturn nil")
		g.L("\t}")
	}
}

// httpProxy 生成随服务启动的边缘文件代理。
func (r *runGen) httpProxy() {
	g := r.g
	fp := r.svc.HTTPProxy
	ext := r.fpExtPkg
	g.L("\t\t// 边缘文件代理：随服务启动；/f/<key> 由 httpproxy 提供。")
	g.L("\t\tfpCfg := %s.Config{", ext)
	if fp.DownloadBaseURL != "" {
		g.L("\t\t\tDownloadBaseURL: %s,", quote(fp.DownloadBaseURL))
	}
	g.L("\t\t\tObserver: %s.Observer(),", r.fpPkg)
	g.L("\t\t\tCacheDir: %s,", quote(fp.CacheDir))
	g.L("\t\t\tMaxSize:  %d,", fp.MaxSizeMB<<20)
	g.L("\t\t\tLog:      true,")
	switch {
	case fp.USBDir != "":
		g.L("\t\t\tUpstream: %s.Upstream{", ext)
		g.L("\t\t\t\tDriver: \"file\",")
		g.L("\t\t\t\tFile:   %s.FileOrigin{Root: %s},", ext, quote(fp.USBDir))
		g.L("\t\t\t},")
	case len(fp.OSSOrigins) > 0:
		g.L("\t\t\tUpstream: %s.Upstream{", ext)
		if fp.OSSAK == "" {
			g.L("\t\t\t\tDriver: \"url\",")
			if fp.CADir != "" {
				g.L("\t\t\t\tURL: %s.URLOrigin{CADir: %s},", ext, quote(fp.CADir))
			}
		} else {
			g.L("\t\t\t\tDriver: \"oss\",")
			g.L("\t\t\t\tOSS: %s.OSS{AccessKey: %s, SecretKey: %s, CADir: %s},", ext, quote(fp.OSSAK), quote(fp.OSSSK), quote(fp.CADir))
		}
		g.L("\t\t\t\tAddresses: []string{")
		for _, addr := range fp.OSSOrigins {
			g.L("\t\t\t\t\t%s,", quote(addr))
		}
		g.L("\t\t\t\t},")
		g.L("\t\t\t},")
	}
	g.L("\t\t}")
	g.L("\t\tfp, err := %s.Start(fpCfg, %s)", ext, quote(fp.ListenAddr))
	g.L("\t\tif err != nil {")
	g.L("\t\t\tlogger.Error(\"start httpproxy failed\", \"err\", err)")
	g.L("\t\t} else {")
	g.L("\t\t\trt.OnClose(fp.Close)")
	g.L("\t\t\t%s.Init(fp, fp.BaseURL())", r.fpPkg)
	g.L("\t\t\trt.OnClose(%s.Close)", r.fpPkg)
	g.L("\t\t\tlogger.Info(\"httpproxy\", \"addr\", fp.Addr(), \"base\", fp.BaseURL())")
	g.L("\t\t}")
	g.L("")
}

// runMethod 生成 Run：阻塞运行，直到 ctx 取消或 Stop。
func (r *runGen) runMethod() {
	g := r.g
	svc := r.svc
	g.L("// Run 运行服务，直到 ctx 取消或调用 Stop。")
	g.L("//")
	g.L("// 这是唯一的网络副作用入口：Start 监听/拨号、执行一次性任务、")
	g.L("// 放开周期任务，然后阻塞等待。正常结束（ctx 取消或 Stop）返回 nil。")
	g.L("func (s *Service) Run(ctx context.Context) error {")
	g.L("\ts.mu.Lock()")
	g.L("\tif s.running {")
	g.L("\t\ts.mu.Unlock()")
	g.L("\t\treturn fmt.Errorf(%s)", quote("prism/boot: "+svc.Name+": already running"))
	g.L("\t}")
	g.L("\tif s.Runtime == nil || s.Handler == nil {")
	g.L("\t\ts.mu.Unlock()")
	g.L("\t\treturn fmt.Errorf(%s)", quote("prism/boot: "+svc.Name+": service not initialized -> Hint: 用 New 构造"))
	g.L("\t}")
	g.L("\ts.running = true")
	g.L("\ts.mu.Unlock()")
	g.L("\tdefer func() {")
	g.L("\t\ts.mu.Lock()")
	g.L("\t\ts.running = false")
	g.L("\t\ts.mu.Unlock()")
	g.L("\t}()")
	g.L("")
	g.L("\trt := s.Runtime")
	g.L("\t// 调度器先暂停：一次性任务跑完再放开，保证登录先于周期发送。")
	g.L("\trt.Scheduler().Pause()")
	g.L("\tif err := rt.RegisterTasks(s.Handler.Tasks()...); err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("register tasks "+svc.Name+": %w"))
	g.L("\t}")
	g.L("\tif err := rt.Start(ctx); err != nil {")
	g.L("\t\ts.stopWithTimeout()")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("start "+svc.Name+": %w"))
	g.L("\t}")
	g.L("")
	g.L("\tif err := s.runOnce(ctx); err != nil {")
	if r.canRetryLogin {
		g.L("\t\t// 登录失败（对端未就绪、被拒、超时）：断开当前连接交给重连循环，")
		g.L("\t\t// 退避重拨后会再跑一次 Once；周期任务保持暂停，Run 继续等待。")
		g.L("\t\trt.Scheduler().Pause()")
		g.L("\t\tif invErr := rt.Invalidate(ctx); invErr != nil {")
		g.L("\t\t\ts.logger.Warn(%s, \"err\", err, \"invalidate\", invErr)", quote("login failed, wait for reconnect"))
		g.L("\t\t} else {")
		g.L("\t\t\ts.logger.Warn(%s, \"err\", err)", quote("login failed, wait for reconnect"))
		g.L("\t\t}")
	} else {
		g.L("\t\ts.stopWithTimeout()")
		g.L("\t\treturn fmt.Errorf(%s, err)", quote("run once tasks "+svc.Name+": %w"))
	}
	g.L("\t}")
	if !r.serverWaitBind {
		g.L("\t// 一次性任务成功：放开周期任务。")
		g.L("\trt.Scheduler().Resume()")
	} else {
		g.L("\t// 服务端有登录绑定：周期任务等第一台设备 bind 成功后再放开（见 assembly.onLogin）。")
	}
	g.L("")
	g.L("\tselect {")
	g.L("\tcase <-ctx.Done():")
	g.L("\tcase <-s.stopCh:")
	g.L("\t}")
	g.L("")
	g.L("\tstopCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)")
	g.L("\tdefer cancel()")
	g.L("\tif err := s.Stop(stopCtx); err != nil {")
	g.L("\t\ts.logger.Warn(\"shutdown failed\", \"service\", %s, \"err\", err)", quote(svc.Name))
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
}

// stopMethod 生成 Stop：幂等停止，可先于 Run 调用。
func (r *runGen) stopMethod() {
	g := r.g
	g.L("// Stop 停止服务；幂等，重复调用返回同一结果。")
	g.L("//")
	g.L("// 可先于 Run 调用（此时只释放装配资源）。调用后 Run 会尽快返回。")
	g.L("func (s *Service) Stop(ctx context.Context) error {")
	g.L("\ts.stopOnce.Do(func() {")
	g.L("\t\tclose(s.stopCh)")
	g.L("\t\trt := s.Runtime")
	g.L("\t\tif rt == nil {")
	g.L("\t\t\treturn")
	g.L("\t\t}")
	g.L("\t\ts.stopErr = rt.Shutdown(ctx)")
	g.L("\t\tif Runtime == rt {")
	g.L("\t\t\tRuntime = nil")
	g.L("\t\t}")
	if r.public {
		facade := g.UseAs(r.p.Module+"/app", facadeAlias(""))
		g.L("\t\tif s.API != nil {")
		g.L("\t\t\t%s.%s = nil", facade, ir.GoIdent(r.svc.Name))
		g.L("\t\t}")
	}
	g.L("\t})")
	g.L("\treturn s.stopErr")
	g.L("}")
	g.L("")
	g.L("// stopWithTimeout 是内部兜底：启动失败时按 3 秒超时清理。")
	g.L("func (s *Service) stopWithTimeout() {")
	g.L("\tctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)")
	g.L("\tdefer cancel()")
	g.L("\t_ = s.Stop(ctx)")
	g.L("}")
	g.L("")
}

// run 生成 Run：保持旧行为的薄封装。
func (r *runGen) run() {
	g := r.g
	g.L("// Run 启动服务 %s，直到 ctx 取消。", r.svc.Name)
	g.L("//")
	g.L("// 等价于 New + Service.Run；需要句柄请直接用 New。")
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\ts, err := New(logger)")
	g.L("\tif err != nil {")
	g.L("\t\treturn err")
	g.L("\t}")
	g.L("\treturn s.Run(ctx)")
	g.L("}")
	g.L("")
}

// plumbing 生成传输选择函数。
func (r *runGen) plumbing() {
	g := r.g
	g.L("// transportFor 按 scheme 选择传输层。")
	g.L("func transportFor(scheme string) %s.Transport {", r.pnet)
	g.L("\tif scheme == \"udp\" {")
	g.L("\t\treturn %s.UDP{}", r.pnet)
	g.L("\t}")
	g.L("\treturn %s.TCP{}", r.pnet)
	g.L("}")
}
