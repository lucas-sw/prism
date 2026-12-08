package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// BootEmitter 生成 gen/boot：编解码装配、路由分发与启停编排。
//
// 设计约束（薄生成、厚运行时）：
//   - 生成代码不写连接循环、重连、ticker、goroutine 调度——这些在 pkg/session；
//   - 生成代码只做三件事：声明路由常量与 Codec 装配、注册 Handler、调用 assembly。
type BootEmitter struct {
	// Descs 是协议名 → 描述（由 pipeline 在编译 .proto 后注入）。
	Descs map[string]*codec.ProtoDesc
}

// descFor 返回该服务的协议描述。
func (e BootEmitter) descFor(svc ir.Service) *codec.ProtoDesc {
	if e.Descs == nil {
		return nil
	}
	return e.Descs[protoStem(svc.Proto)]
}

// Name 实现 Emitter。
func (BootEmitter) Name() string { return "boot" }

// Emit 实现 Emitter。
func (e BootEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	var out []Artifact
	for _, svc := range sortedService(p) {
		files, err := e.emitService(p, svc)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", svc.Name, err)
		}
		out = append(out, files...)
	}
	entry, err := emitBootEntry(p)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: "gen/boot/boot.go", Content: entry, Policy: Overwrite})
	return out, nil
}

// emitService 生成单个服务的 boot 包。
func (e BootEmitter) emitService(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "gen/boot/" + svc.Name
	var out []Artifact

	// ① codec.go：命令表 + Matcher + Codec（由驱动产出固定部分，此处补 Protocol）。
	codecFile, err := e.emitCodecFile(p, svc)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/codec.go", Content: codecFile, Policy: Overwrite})

	// ② bind.go：登录绑定（仅声明了 bind 的服务）。
	if svc.HasBind() {
		bindFile, err := emitBind(p, svc, e.descFor(svc))
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/bind.go", Content: bindFile, Policy: Overwrite})
	}

	// ③ 分发胶水已由 services/<svc>/handler/z_handler.go 承担（见 SkeletonEmitter）。

	// ④ envelope.go：信封 codec（仅 envelope 模式）。
	if env, ok, err := e.emitEnvelope(p, svc); err != nil {
		return nil, err
	} else if ok {
		out = append(out, Artifact{Path: dir + "/envelope.go", Content: env, Policy: Overwrite})
	}

	// ⑤ run.go：启停编排。
	runFile, err := e.emitRun(p, svc)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/run.go", Content: runFile, Policy: Overwrite})
	return out, nil
}

// emitCodecFile 生成 codec.go：驱动产出命令表，本函数据此补齐 Protocol。
func (e BootEmitter) emitCodecFile(p *ir.Project, svc ir.Service) ([]byte, error) {
	driver, err := codec.Lookup(svc.Codec.Type)
	if err != nil {
		return nil, err
	}
	g := goFile("boot")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	g.Use("google.golang.org/protobuf/proto")
	g.Use("fmt")

	// Protocol 是本服务的协议实现：匹配器 + 编解码。
	g.L("// Protocol 是本服务的协议实现：匹配器 + 编解码。")
	g.L("type Protocol struct{}")
	g.L("")
	g.L("// IsReply 实现 session.Matcher。")
	g.L("func (Protocol) IsReply(cmd uint32) bool { return IsReply(cmd) }")
	g.L("")
	g.L("// RequestOf 实现 session.Matcher。")
	g.L("func (Protocol) RequestOf(replyCmd uint32) (uint32, bool) { return RequestOf(replyCmd) }")
	g.L("")
	g.L("// ReplyOf 实现 session.Matcher。")
	g.L("func (Protocol) ReplyOf(reqCmd uint32) (uint32, bool) { return ReplyOf(reqCmd) }")
	g.L("")

	// 驱动负责命令表与配对表。
	if err := driver.Emit(g, svc); err != nil {
		return nil, err
	}
	g.L("")

	// 命令号只在单个协议内唯一：工厂必须按服务生成，
	// 否则多协议同仓时相同 cmd 会互相覆盖，解出错误的类型。
	g.L("// newMessage 按命令号构造本协议的消息。")
	g.L("func newMessage(cmd uint32) proto.Message {")
	g.L("\tswitch cmd {")
	seenMsg := map[string]bool{}
	for _, r := range svc.Routes {
		if r.HasCmd && !seenMsg[fmt.Sprintf("0x%02X", r.Cmd)] {
			seenMsg[fmt.Sprintf("0x%02X", r.Cmd)] = true
			g.L("\tcase 0x%02X:", r.Cmd)
			g.L("\t\treturn &%s.%s{}", pb, ir.GoIdent(r.Req))
		}
		if r.HasResp && !seenMsg[fmt.Sprintf("0x%02X", r.RespCmd)] {
			seenMsg[fmt.Sprintf("0x%02X", r.RespCmd)] = true
			g.L("\tcase 0x%02X:", r.RespCmd)
			g.L("\t\treturn &%s.%s{}", pb, ir.GoIdent(r.Resp))
		}
	}
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
	g.L("// Decode 按命令号解析载荷。")
	g.L("func (Protocol) Decode(cmd uint32, payload []byte) (proto.Message, error) {")
	g.L("\tmsg := newMessage(cmd)")
	g.L("\tif msg == nil {")
	g.L("\t\treturn nil, fmt.Errorf(\"unknown command 0x%%02X\", cmd)")
	g.L("\t}")
	g.L("\tif err := proto.Unmarshal(payload, msg); err != nil {")
	g.L("\t\treturn nil, err")
	g.L("\t}")
	g.L("\treturn msg, nil")
	g.L("}")
	g.L("")

	g.L("// Encode 按命令号序列化消息。")
	g.L("func (Protocol) Encode(cmd uint32, msg proto.Message) ([]byte, error) { return proto.Marshal(msg) }")
	g.L("")

	g.L("// Framing 返回线格式名。")
	g.L("func (Protocol) Framing() string { return %s }", quote(svc.Codec.Type))
	g.L("")

	// 下面三个导出钩子给观测/调试工具用（如控制台手动发帧）：
	// 没有它们，工具只能看到命令号，既拿不到消息名，也构造不出消息。
	g.L("// NewMessage 按命令号构造本协议的消息；未知命令返回 nil。")
	g.L("func NewMessage(cmd uint32) proto.Message { return newMessage(cmd) }")
	g.L("")
	g.L("// MessageName 返回命令号对应的消息名；未知命令返回空串。")
	g.L("func MessageName(cmd uint32) string {")
	g.L("\tswitch cmd {")
	seenName := map[uint32]bool{}
	for _, r := range svc.Routes {
		if r.HasCmd && !seenName[r.Cmd] {
			seenName[r.Cmd] = true
			g.L("\tcase 0x%02X:", r.Cmd)
			g.L("\t\treturn %s", quote(r.Req))
		}
		if r.HasResp && !seenName[r.RespCmd] {
			seenName[r.RespCmd] = true
			g.L("\tcase 0x%02X:", r.RespCmd)
			g.L("\t\treturn %s", quote(r.Resp))
		}
	}
	g.L("\t}")
	g.L("\treturn \"\"")
	g.L("}")
	g.L("")
	g.L("// CommandInfo 描述本服务认识的一个命令。")
	g.L("type CommandInfo struct {")
	g.L("\tCmd  uint32")
	g.L("\tName string")
	g.L("\t// Reply 为 true 表示这是应答命令。")
	g.L("\tReply bool")
	g.L("}")
	g.L("")
	g.L("// Commands 返回本服务的全部命令（供控制台列下拉框）。")
	g.L("func Commands() []CommandInfo {")
	g.L("\treturn []CommandInfo{")
	seenCmdInfo := map[uint32]bool{}
	for _, r := range svc.Routes {
		if r.HasCmd && !seenCmdInfo[r.Cmd] {
			seenCmdInfo[r.Cmd] = true
			g.L("\t\t{Cmd: 0x%02X, Name: %s},", r.Cmd, quote(r.Req))
		}
		if r.HasResp && !seenCmdInfo[r.RespCmd] {
			seenCmdInfo[r.RespCmd] = true
			g.L("\t\t{Cmd: 0x%02X, Name: %s, Reply: true},", r.RespCmd, quote(r.Resp))
		}
	}
	g.L("\t}")
	g.L("}")

	return g.Bytes()
}

// emitBind 生成 bind.go：登录身份提取。
func emitBind(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) ([]byte, error) {
	r, ok := svc.BindRoute()
	if !ok {
		return nil, fmt.Errorf("[bind] %s: 未声明 bind 路由", svc.Name)
	}
	// 生成前必须确认 bind 字段存在且为 string：否则会产出
	// req.GetXxx() 无法编译的代码，报错也要等到 go build 才暴露。
	if err := checkBindField(desc, svc, r); err != nil {
		return nil, err
	}
	g := goFile("boot")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	g.Use("google.golang.org/protobuf/proto")

	g.L("// LoginCmd 是声明了 bind 的登录命令（来自路由 %s）。", r.Name)
	g.L("const LoginCmd uint32 = 0x%02X", r.Cmd)
	g.L("")
	g.L("// LoginKey 从登录请求 %s 中提取连接身份（字段 %s）。", r.Req, r.Bind)
	g.L("func LoginKey(m proto.Message) string {")
	g.L("\treq, ok := m.(*%s.%s)", pb, ir.GoIdent(r.Req))
	g.L("\tif !ok {")
	g.L("\t\treturn \"\"")
	g.L("\t}")
	g.L("\treturn req.Get%s()", ir.GoIdent(r.Bind))
	g.L("}")

	return g.Bytes()
}

// checkBindField 校验 bind 指向的字段存在且为 string。
func checkBindField(desc *codec.ProtoDesc, svc ir.Service, r ir.Route) error {
	if desc == nil {
		return nil // 无描述符时跳过（由 codec 层另行校验）
	}
	m, ok := desc.Messages[r.Req]
	if !ok {
		return fmt.Errorf("[bind] 登录消息 %q 不存在 -> Hint: 检查 [[route]] req", r.Req)
	}
	f, ok := m.Field(r.Bind)
	if !ok {
		return fmt.Errorf("[bind] 登录消息 %s 没有字段 %q -> Hint: bind 必须指向 %s 里的字段",
			r.Req, r.Bind, r.Req)
	}
	if !strings.EqualFold(f.Type, "string") {
		return fmt.Errorf("[bind] bind 字段 %s.%s 的类型是 %s，必须是 string -> Hint: 身份要能当 ClientID",
			r.Req, r.Bind, strings.ToLower(f.Type))
	}
	return nil
}

// emitRun 生成 run.go：装配与启停。
func (e BootEmitter) emitRun(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("boot")
	svcPkg := g.Use(p.Module + "/services/" + svc.Name + "/handler")
	pb := ""
	// 只有「本端就是发起端」时才真的会生成周期任务，否则 pb 无人使用，
	// 导入会变成 unused（envelope 模式下 server 端曾因此编译失败）。
	if len(svc.TriggerRoutes()) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	}
	g.Use("github.com/lucas-sw/prism/pkg/assembly")
	frame := g.UseAs("github.com/lucas-sw/prism/pkg/frame", "pframe")
	pnet := g.UseAs("github.com/lucas-sw/prism/pkg/net", "pnet")
	interpkg := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	g.Use("context")
	g.Use("fmt")
	g.Use("log/slog")
	g.Use("time")

	g.L("// Runtime 是 Run 启动后暴露的运行时句柄。")
	g.L("//")
	g.L("// 供控制台 / 观测工具（如 prismtt）在 Run 期间订阅帧、手动发帧；")
	g.L("// 进程退出后置回 nil。业务代码不要依赖它。")
	g.L("var Runtime *assembly.Runtime")
	g.L("")
	g.L("// Protocol 暴露本服务的协议实现，工具据此编解码。")
	g.L("var Proto = Protocol{}")
	g.L("")
	if svc.Role == ir.RoleServer {
		g.Use("sync")
		g.L("// ready 在监听成功后关闭：pkg/app 据此先起 server、再起依赖它的 client。")
		g.L("var (")
		g.L("\treadyOnce sync.Once")
		g.L("\treadyCh   = make(chan struct{})")
		g.L(")")
		g.L("")
		g.L("// Ready 返回就绪信号：监听成功后关闭。")
		g.L("func Ready() <-chan struct{} { return readyCh }")
		g.L("")
	} else {
		g.L("// Ready 只对监听端有意义；拨号端由重连循环自己兜底。")
		g.L("func Ready() <-chan struct{} { return nil }")
		g.L("")
	}
	g.L("// Run 启动服务 %s，直到 ctx 取消。", svc.Name)
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\tcfg := assembly.Config{")
	g.L("\t\tService: assembly.ServiceConfig{")
	g.L("\t\t\tName: %s, Role: %s, Addr: %s, ClientID: %s,", quote(svc.Name), quote(string(svc.Role)), quote(svc.Addr), quote(clientID(svc)))
	g.L("\t\t\tReconnectEvery: %d,", svc.Reconnect)
	g.L("\t\t},")
	g.L("\t\tProtocol: assembly.ProtocolConfig{Framing: %s, Timeout: %d},", quote(svc.Codec.Type), int(svc.Timeout.Seconds()))
	g.L("\t\tLog:      assembly.LogConfig{Level: \"info\"},")
	g.L("\t}")
	g.L("")
	g.L("\tvar impl *%s.Handler", svcPkg)
	g.L("")
	g.L("\tvar rt *assembly.Runtime")
	g.L("\tbp := assembly.Blueprint{")
	g.L("\t\tProtocol:  Protocol{},")
	g.L("\t\tLogger:    logger,")
	g.L("\t\tTransport: transportFor(%s),", quote(svc.Scheme))
	g.L("\t\tWirer:     wirerFor(%s, %s),", quote(svc.Scheme), quote(svc.Codec.Type))
	g.L("\t\tFramer:    framerFor(%s),", quote(svc.Codec.Type))
	if svc.Codec.Type == "envelope" {
		g.L("\t\tEnvelope:  EnvelopeCodec(),")
	}
	if svc.HasBind() && svc.Role == ir.RoleServer {
		g.L("\t\tLoginCmd:  LoginCmd,")
		g.L("\t\tLoginKey:  LoginKey,")
	}
	if svc.Role == ir.RoleServer {
		g.L("\t\tOnListen: func(string) { readyOnce.Do(func() { close(readyCh) }) },")
	}
	g.L("\t}")
	g.L("\t// Setup 在运行时核心就绪后回调：此时 rt.Egress()/ClientConn()/Sender() 都能用，")
	g.L("\t// 业务构造 handler 时即可注入出站能力，不必再「先 Build 再 SetNotify」打补丁。")
	g.L("\tbp.Setup = func(rt *assembly.Runtime) (map[uint32]%s.Handler, error) {", interpkg)
	g.L("\t\timpl = %s.NewWith(rt)", svcPkg)
	if svc.HasBind() && svc.Role == ir.RoleServer {
		g.L("\t\timpl.SetTo(func(clientID string) %s.Conn { return rt.PeerConn(clientID) })", interpkg)
	}
	if svc.DB.Enabled {
		// 数据层由契约 [db].enabled 打开；未启用的工程不生成这段，也不 import pkg/db。
		g.L("\t\tif err := impl.Store.Open(ctx); err != nil {")
		g.L("\t\t\treturn nil, fmt.Errorf(%s, err)", quote("open db "+svc.Name+": %w"))
		g.L("\t\t}")
		g.L("\t\trt.OnClose(func() error { return impl.Store.Close() })")
	}
	g.L("\t\treturn impl.Handlers(), nil")
	g.L("\t}")
	// 登录成功统一走 OnLogin：客户端（收到 LoginAns）与服务端（设备 bind）都触发。
	g.L("\t// 登录成功后把出站能力交给业务；子服务在这里启动。")
	if svc.Role == ir.RoleServer {
		g.L("\tbp.OnOnline = func(clientID string) {")
		g.L("\t\timpl.OnLogin(ctx, clientID, rt.Router())")
		g.L("\t}")
	} else {
		g.L("\tbp.OnOnline = func(clientID string) {")
		g.L("\t\timpl.OnLogin(ctx, clientID, rt.Sender())")
		g.L("\t}")
	}
	g.L("\tbp.OnOffline = func(clientID string) {")
	g.L("\t\timpl.OnOffline(clientID)")
	g.L("\t}")
	g.L("")
	g.L("\trt, err := assembly.Build(cfg, bp)")
	g.L("\tif err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("build "+svc.Name+": %w"))
	g.L("\t}")
	g.L("\tRuntime = rt")
	g.L("\tdefer func() { Runtime = nil }()")
	// 注入本服务的跨服务门面：public 路由生成的方法在这里生效。
	if serviceHasPublic(p, svc.Name) {
		apiPkg := g.Use(svc.Pkg(p.Module))
		facadePkg := g.Use(p.Module + "/gen/p")
		g.L("\t%s.%s = %s.NewAPI(impl)", facadePkg, ir.GoIdent(svc.Name), apiPkg)
	}
	// 周期任务：生成物只声明数据，装配交给 interaction.NewTasks。
	if routes := svc.TriggerRoutes(); len(routes) > 0 {
		inter := interpkg
		g.Use("google.golang.org/protobuf/proto")
		g.L("\t// onReply 是统一应答回调；客户端把 LoginAns 当作「登录成功」。")
		g.L("\t// 服务端由 bind 触发，见 bp.OnOnline。")
		g.L("\tonReply := func(cmd uint32, resp proto.Message, err error) {")
		if bind, ok := svc.BindRoute(); ok && svc.Role == ir.RoleClient {
			g.L("\t\tif cmd == %s.Cmd%s && err == nil {", pb, ir.GoIdent(bind.Name))
			g.L("\t\t\trt.Scheduler().Resume() // 登录成功，定时任务从这里开始计时")
			g.L("\t\t\timpl.OnLogin(ctx, rt.ClientID(), rt.Sender())")
			g.L("\t\t\tgo func() { _, _, _ = rt.TryResumeJobs(ctx, rt.ClientID()) }()")
			g.L("\t\t}")
		}
		g.L("\t\timpl.OnReply(cmd, resp, err)")
		g.L("\t}")
		g.L("")
		g.L("\t// 周期任务：命令号、间隔、构造与应答容器，装配由运行时完成。")
		// send：客户端走自身连接，服务端逐连接广播。
		if svc.Role == ir.RoleServer {
			g.L("\tsend := func(c *%s.Context, cmd uint32, req, resp proto.Message) error {", inter)
			g.L("\t\tfor _, peer := range rt.Peers() {")
			g.L("\t\t\tif resp == nil {")
			g.L("\t\t\t\t_ = rt.Egress().Send(c.Ctx(), peer, cmd, req)")
			g.L("\t\t\t} else {")
			g.L("\t\t\t\t_ = rt.Egress().Call(c.Ctx(), peer, cmd, req, resp)")
			g.L("\t\t\t}")
			g.L("\t\t}")
			g.L("\t\treturn nil")
			g.L("\t}")
		} else {
			g.L("\tsend := func(c *%s.Context, cmd uint32, req, resp proto.Message) error {", inter)
			g.L("\t\tif resp == nil {")
			g.L("\t\t\treturn rt.Egress().Send(c.Ctx(), rt.ClientConn(), cmd, req)")
			g.L("\t\t}")
			g.L("\t\treturn rt.Egress().Call(c.Ctx(), rt.ClientConn(), cmd, req, resp)")
			g.L("\t}")
		}
		g.L("\tif err := rt.RegisterTasks(%s.NewTasks([]%s.TaskSpec{", inter, inter)
		for _, r := range routes {
			g.L("\t\t{")
			g.L("\t\t\tLabel: %s, Cmd: %s.Cmd%s, Every: %d, LoginAfter: %d,",
				quote(r.Name), pb, ir.GoIdent(r.Name), int64(r.Trigger.Interval), int64(r.Trigger.LoginAfter))
			g.L("\t\t\tBuild: func() proto.Message {")
			g.L("\t\t\t\treq := &%s.%s{", pb, ir.GoIdent(r.Req))
			for _, f := range stringFields(e.descFor(svc), r.Req) {
				if r.Bind != "" && strings.EqualFold(f, r.Bind) {
					// 身份来自运行时（可用 SetClientID 改），不写死进契约。
					g.L("\t\t\t\t\t%s: rt.ClientID(),", ir.GoIdent(f))
					continue
				}
				if !descriptiveField(f) {
					continue
				}
				g.L("\t\t\t\t\t%s: %s + time.Now().Format(\"15:04:05\"),", ir.GoIdent(f), quote("ping@"))
			}
			g.L("\t\t\t\t}")
			g.L("\t\t\t\treturn req")
			g.L("\t\t\t},")
			if !r.Unary() {
				g.L("\t\t\tNewResp: func() proto.Message { return &%s.%s{} },", pb, ir.GoIdent(r.Resp))
			}
			g.L("\t\t},")
		}
		g.L("\t}, send, onReply)...); err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("")
	}
	g.L("\tif impl.OnStart != nil {")
	g.L("\t\tif err := impl.OnStart(ctx); err != nil {")
	g.L("\t\t\treturn err")
	g.L("\t\t}")
	g.L("\t}")
	// 可持久化任务：业务实现了 Jobs() 才接线，老工程无需改动。
	g.L("\t// 可持久化任务：实现了 Jobs() 才接线（启动与登录各扫一次）。")
	g.L("\tif j, ok := any(impl).(interface{ Jobs() *%s.JobRunner }); ok {", interpkg)
	g.L("\t\tif runner := j.Jobs(); runner != nil {")
	g.L("\t\t\trt.SetJobs(runner)")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\tif err := rt.Start(ctx); err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("start "+svc.Name+": %w"))
	g.L("\t}")
	if _, hasBind := svc.BindRoute(); svc.Role == ir.RoleClient && !hasBind {
		// 没有登录流程的客户端：拨号成功即视为「身份已确立」，
		// 在这里触发 OnLogin 并放开定时任务。
		g.L("\trt.Scheduler().Resume()")
		g.L("\timpl.OnLogin(ctx, rt.ClientID(), rt.Sender())")
	} else if len(svc.TriggerRoutes()) > 0 && !(svc.Role == ir.RoleClient && hasBind) {
		g.L("\trt.Scheduler().Resume()")
	}
	g.L("\tdefer func() {")
	g.L("\t\ts, cancel := context.WithTimeout(context.Background(), 3*time.Second)")
	g.L("\t\tdefer cancel()")
	g.L("\t\t_ = rt.Shutdown(s)")
	g.L("\t\tif impl.OnStop != nil {")
	g.L("\t\t\t_ = impl.OnStop(context.Background())")
	g.L("\t\t}")
	g.L("\t}()")
	g.L("")
	g.L("\t<-ctx.Done()")
	g.L("\treturn nil")
	g.L("}")
	g.L("")

	// 传输/外壳/定位器：按 scheme + codec 选择。
	g.L("// transportFor 按 scheme 选择传输层。")
	g.L("func transportFor(scheme string) %s.Transport {", pnet)
	g.L("\tif scheme == \"udp\" {")
	g.L("\t\treturn %s.UDP{}", pnet)
	g.L("\t}")
	g.L("\treturn %s.TCP{}", pnet)
	g.L("}")
	g.L("")
	g.L("// wirerFor 按 scheme + 线格式选择组帧方式。")
	g.L("func wirerFor(scheme, codecType string) %s.Wirer {", pnet)
	g.L("\tif scheme == \"udp\" {")
	g.L("\t\treturn %s.UnsizedDatagramWirer{}", pnet)
	g.L("\t}")
	g.L("\tif codecType == \"cmd32\" {")
	g.L("\t\treturn %s.LengthPrefix32Wirer{}", pnet)
	g.L("\t}")
	g.L("\treturn %s.LengthPrefixWirer{}", pnet)
	g.L("}")
	g.L("")
	g.L("// framerFor 按线格式选择命令号定位方式。")
	g.L("func framerFor(codecType string) %s.Framer {", frame)
	g.L("\tswitch codecType {")
	g.L("\tcase \"cmd32\":")
	g.L("\t\treturn %s.FixedHeaderFramer{}", frame)
	g.L("\tcase \"envelope\":")
	g.L("\t\treturn %s.WholeBodyFramer{}", frame)
	g.L("\t}")
	g.L("\treturn %s.CmdPrefixFramer{}", frame)
	g.L("}")

	return g.Bytes()
}

// emitBootEntry 生成 gen/boot/boot.go：按契约拉起全部服务。
func emitBootEntry(p *ir.Project) ([]byte, error) {
	g := goFile("boot")
	g.Use("context")
	g.Use("log/slog")
	g.Use("os")
	g.UseAs("github.com/lucas-sw/prism/pkg/app", "app")
	for _, svc := range sortedService(p) {
		g.UseAs(p.Module+"/gen/boot/"+svc.Name, bootAlias(svc.Name))
	}
	// 门面注入分两路：
	//   - 声明了 public 路由的服务：由它自己的 run.go 用 handler 实例注入；
	//   - 其余（手写 api.go）：在这里注入 NewAPI(nil)，维持原有行为。
	var handFacades []ir.Facade
	for _, f := range p.Facades {
		if len(f.Methods) > 0 && !serviceHasPublic(p, f.Service) {
			handFacades = append(handFacades, f)
		}
	}
	if len(handFacades) > 0 {
		g.Use(p.Module + "/gen/p")
		for _, f := range handFacades {
			g.UseAs(p.Module+"/services/"+f.Service, facadeAlias(f.Service))
		}
	}

	g.L("// RegisterAll 注入手写门面并注册全部服务。")
	g.L("//")
	g.L("// 顺序不在这里决定：pkg/app 按 order → 角色（server 先）→ 名字排序，")
	g.L("// 并在 server 就绪（Ready 关闭）后才拉起下一个服务。")
	g.L("func RegisterAll() {")
	if len(handFacades) > 0 {
		g.L("\t// 手写门面：服务启动前注入，保证 p.<Service> 可解析。")
		for _, f := range handFacades {
			g.L("\tp.%s = %s.NewAPI(nil)", ir.GoIdent(f.Service), facadeAlias(f.Service))
		}
		g.L("")
	}
	for _, svc := range sortedService(p) {
		g.L("\tapp.Register(app.Spec{")
		g.L("\t\tName: %s, Role: %s, Order: %d,", quote(svc.Name), quote(string(svc.Role)), svc.Order)
		g.L("\t\tRun: %s.Run, Ready: %s.Ready(),", bootAlias(svc.Name), bootAlias(svc.Name))
		g.L("\t})")
	}
	g.L("}")
	g.L("")
	g.L("// Run 拉起注册的服务：默认全部，可用 -services=a,b 或 PRISM_SERVICES 只起一部分。")
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\tRegisterAll()")
	g.L("\treturn app.Run(ctx, logger, app.Only(app.ServicesFromArgs(os.Args[1:])...))")
	g.L("}")
	g.L("")
	g.L("// MustRun 是 main 的极简入口：失败直接退出。")
	g.L("func MustRun(ctx context.Context) {")
	g.L("\tlogger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))")
	g.L("\tif err := Run(ctx, logger); err != nil {")
	g.L("\t\tlogger.Error(\"service failed\", \"err\", err)")
	g.L("\t\tos.Exit(1)")
	g.L("\t}")
	g.L("}")

	return g.Bytes()
}

// clientID 给 client 服务一个默认身份。
func clientID(svc ir.Service) string {
	if svc.Role == ir.RoleClient {
		return svc.Name + "-001"
	}
	return ""
}

// bootAlias 返回 gen/boot/<svc> 的 import 别名。
func bootAlias(name string) string {
	return "svc" + ir.GoIdent(name)
}

// facadeAlias 返回 services/<svc> 的 import 别名。
func facadeAlias(name string) string {
	return "svcapi" + ir.GoIdent(name)
}

// stringFields 返回消息里的 string 字段名（用于给示例任务填内容）。
func stringFields(desc *codec.ProtoDesc, msg string) []string {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[msg]
	if !ok {
		return nil
	}
	var out []string
	for _, f := range m.Fields {
		if f.Type == "STRING" && !f.Repeated {
			out = append(out, f.Name)
		}
	}
	return out
}

// emitEnvelope 生成 gen/boot/<svc>/envelope.go：信封 codec。
//
// 仅在 codec = envelope 时产出。命令号来自 oneof 分支字段号。
func (e BootEmitter) emitEnvelope(p *ir.Project, svc ir.Service) ([]byte, bool, error) {
	if svc.Codec.Type != "envelope" {
		return nil, false, nil
	}
	desc := e.descFor(svc)
	msg, _ := svc.Codec.Options["msg"].(string)
	if desc == nil || msg == "" {
		return nil, false, fmt.Errorf("[codec:envelope] 缺少 msg 或协议描述")
	}
	m, ok := desc.Messages[msg]
	if !ok {
		return nil, false, fmt.Errorf("[codec:envelope] 找不到信封消息 %q", msg)
	}

	// 收集 oneof 分支：消息名 → 字段号 + 分支字段名。
	type branch struct {
		msg    string
		number int32
		field  string
	}
	var branches []branch
	for _, fields := range m.Oneofs {
		for _, name := range fields {
			f, ok := m.Field(name)
			if !ok || f.TypeName == "" {
				continue
			}
			branches = append(branches, branch{
				msg:    codec.TrimPkg(f.TypeName, desc.Package),
				number: f.Number,
				field:  f.Name,
			})
		}
	}
	if len(branches) == 0 {
		return nil, false, fmt.Errorf("[codec:envelope] 信封消息 %q 没有 oneof 分支", msg)
	}

	// 应答消息集合：用于 Decode 标记 IsResp。
	reply := map[string]bool{}
	for _, r := range svc.Routes {
		if r.Resp != "" {
			reply[r.Resp] = true
		}
	}

	g := goFile("boot")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	sess := g.Use("github.com/lucas-sw/prism/pkg/session")
	g.Use("fmt")
	g.Use("google.golang.org/protobuf/proto")

	g.L("// EnvelopeCodec 返回基于 %s + oneof 的信封编解码器。", msg)
	g.L("func EnvelopeCodec() %s.EnvelopeCodec { return envelopeCodec{} }", sess)
	g.L("")
	g.L("type envelopeCodec struct{}")
	g.L("")
	g.L("// Decode 把整帧解成 Envelope。")
	g.L("func (envelopeCodec) Decode(frame []byte) (%s.Envelope, error) {", sess)
	g.L("\tpkt := &%s.%s{}", pb, ir.GoIdent(msg))
	g.L("\tif err := proto.Unmarshal(frame, pkt); err != nil {")
	g.L("\t\treturn %s.Envelope{}, err", sess)
	g.L("\t}")
	g.L("\tenv := %s.Envelope{ReqID: uint32(pkt.GetSeq()), Raw: pkt}", sess)
	g.L("\tswitch body := pkt.Body.(type) {")
	for _, b := range branches {
		g.L("\tcase *%s.%s_%s:", pb, ir.GoIdent(msg), ir.GoIdent(b.field))
		g.L("\t\tenv.Cmd = 0x%02X", b.number)
		g.L("\t\tenv.Body.Msg = body.%s", ir.GoIdent(b.field))
		g.L("\t\tif raw, err := proto.Marshal(body.%s); err == nil {", ir.GoIdent(b.field))
		g.L("\t\t\tenv.Body.Raw = raw")
		g.L("\t\t}")
		if reply[b.msg] {
			g.L("\t\tenv.IsResp = true")
		}
	}
	g.L("\tdefault:")
	g.L("\t\treturn %s.Envelope{}, fmt.Errorf(\"envelope: unknown body %%T\", body)", sess)
	g.L("\t}")
	g.L("\treturn env, nil")
	g.L("}")
	g.L("")
	g.L("// Encode 把 Envelope 编回整帧。")
	g.L("func (envelopeCodec) Encode(env %s.Envelope) ([]byte, error) {", sess)
	g.L("\tpkt := &%s.%s{Seq: uint64(env.ReqID)}", pb, ir.GoIdent(msg))
	g.L("\tmsg := envelopeMessage(env)")
	g.L("\tif msg == nil {")
	g.L("\t\treturn nil, fmt.Errorf(\"envelope: unknown cmd 0x%%02X\", env.Cmd)")
	g.L("\t}")
	g.L("\tswitch m := msg.(type) {")
	for _, b := range branches {
		g.L("\tcase *%s.%s:", pb, ir.GoIdent(b.msg))
		g.L("\t\tpkt.Body = &%s.%s_%s{%s: m}", pb, ir.GoIdent(msg), ir.GoIdent(b.field), ir.GoIdent(b.field))
	}
	g.L("\tdefault:")
	g.L("\t\treturn nil, fmt.Errorf(\"envelope: 无法编码 %%T\", msg)")
	g.L("\t}")
	g.L("\treturn proto.Marshal(pkt)")
	g.L("}")
	g.L("")
	g.L("// BuildReply 以请求为模板构造应答。")
	g.L("func (envelopeCodec) BuildReply(req %s.Envelope, payload []byte) %s.Envelope {", sess, sess)
	g.L("\treply := req")
	g.L("\treply.IsResp = true")
	g.L("\treply.Body = %s.EnvelopeBody{Raw: payload}", sess)
	g.L("\treturn reply")
	g.L("}")
	g.L("")
	g.L("// envelopeMessage 把载荷交给编码器。")
	g.L("func envelopeMessage(env %s.Envelope) proto.Message {", sess)
	g.L("\tif m, ok := env.Body.Msg.(proto.Message); ok {")
	g.L("\t\treturn m")
	g.L("\t}")
	g.L("\tmsg := newMessage(env.Cmd)")
	g.L("\tif msg == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\tif len(env.Body.Raw) > 0 {")
	g.L("\t\tif err := proto.Unmarshal(env.Body.Raw, msg); err != nil {")
	g.L("\t\t\treturn nil")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\treturn msg")
	g.L("}")

	src, err := g.Bytes()
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
}

// descriptiveField 判断字段是否适合放演示用的时间戳。
//
// 只给描述性字段填内容；id / secret / code 这类身份或键值字段保持零值，
// 否则 bind 字段会被写成 "ping@HH:MM:SS"，服务端注册的身份就是脏的。
func descriptiveField(name string) bool {
	switch strings.ToLower(name) {
	case "msg", "message", "text", "content", "reason", "desc", "description":
		return true
	}
	return false
}

// serviceHasPublic 报告该服务是否声明了 public 路由。
func serviceHasPublic(p *ir.Project, svcName string) bool {
	for _, svc := range p.Services {
		if svc.Name == svcName {
			return len(svc.PublicRoutes()) > 0
		}
	}
	return false
}

// facadeOf 返回该服务的门面名；出现在门面表里就需要注入。
//
// 门面表来自 api.go 的 AST 扫描：public 路由会生成方法，
// 业务手写的 api.go 方法同样算。
func facadeOf(p *ir.Project, svcName string) string {
	for _, f := range p.Facades {
		if f.Service == svcName {
			return f.Service
		}
	}
	return ""
}
