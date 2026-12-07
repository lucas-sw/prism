package emitter

import (
	"fmt"
	"strings"
	"time"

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
		bindFile, err := emitBind(p, svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/bind.go", Content: bindFile, Policy: Overwrite})
	}

	// ③ handlers.go：强类型 Handler 接口 + 分发胶水（仅本端有入站命令时）。
	if hs, ok, err := e.emitHandlers(p, svc); err != nil {
		return nil, err
	} else if ok {
		out = append(out, Artifact{Path: dir + "/handlers.go", Content: hs, Policy: Overwrite})
	}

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
			g.L("\t\treturn &%s.%s{}", pb, r.Req)
		}
		if r.HasResp && !seenMsg[fmt.Sprintf("0x%02X", r.RespCmd)] {
			seenMsg[fmt.Sprintf("0x%02X", r.RespCmd)] = true
			g.L("\tcase 0x%02X:", r.RespCmd)
			g.L("\t\treturn &%s.%s{}", pb, r.Resp)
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

	return g.Bytes()
}

// emitBind 生成 bind.go：登录身份提取。
func emitBind(p *ir.Project, svc ir.Service) ([]byte, error) {
	r, _ := svc.BindRoute()
	g := goFile("boot")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	g.Use("google.golang.org/protobuf/proto")

	g.L("// LoginCmd 是声明了 bind 的登录命令（来自路由 %s）。", r.Name)
	g.L("const LoginCmd uint32 = 0x%02X", r.Cmd)
	g.L("")
	g.L("// LoginKey 从登录请求 %s 中提取连接身份（字段 %s）。", r.Req, r.Bind)
	g.L("func LoginKey(m proto.Message) string {")
	g.L("\treq, ok := m.(*%s.%s)", pb, r.Req)
	g.L("\tif !ok {")
	g.L("\t\treturn \"\"")
	g.L("\t}")
	g.L("\treturn req.Get%s()", ir.GoIdent(r.Bind))
	g.L("}")

	return g.Bytes()
}

// emitRun 生成 run.go：装配与启停。
func (e BootEmitter) emitRun(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("boot")
	svcPkg := g.Use(p.Module + "/services/" + svc.Name + "/handler")
	pb := ""
	// 只有「本端就是发起端」时才真的会生成周期任务，否则 pb 无人使用，
	// 导入会变成 unused（envelope 模式下 server 端曾因此编译失败）。
	if len(svc.IntervalRoutes()) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	}
	g.Use("github.com/lucas-sw/prism/pkg/assembly")
	frame := g.UseAs("github.com/lucas-sw/prism/pkg/frame", "pframe")
	pnet := g.UseAs("github.com/lucas-sw/prism/pkg/net", "pnet")
	g.Use("context")
	g.Use("fmt")
	g.Use("log/slog")
	g.Use("time")

	g.L("// Run 启动服务 %s，直到 ctx 取消。", svc.Name)
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\tcfg := assembly.Config{")
	g.L("\t\tService: assembly.ServiceConfig{")
	g.L("\t\t\tName: %s, Role: %s, Addr: %s, ClientID: %s,", quote(svc.Name), quote(string(svc.Role)), quote(svc.Addr), quote(clientID(svc)))
	g.L("\t\t\tReconnect: %s, ReconnectEvery: %d,", quote(formatDur(svc.Reconnect)), svc.Reconnect)
	g.L("\t\t},")
	g.L("\t\tProtocol: assembly.ProtocolConfig{Framing: %s, Timeout: %d},", quote(svc.Codec.Type), int(svc.Timeout.Seconds()))
	g.L("\t\tLog:      assembly.LogConfig{Level: \"info\"},")
	g.L("\t}")
	g.L("")
	g.L("\timpl := %s.New()", svcPkg)
	if svc.DB.Enabled {
		// 数据层由契约 [db].enabled 打开；未启用的工程不生成这段，也不 import pkg/db。
		g.L("\tif err := impl.Store.Open(ctx); err != nil {")
		g.L("\t\treturn fmt.Errorf(%s, err)", quote("open db "+svc.Name+": %w"))
		g.L("\t}")
		g.L("\tdefer func() { _ = impl.Store.Close() }()")
	}
	g.L("")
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
	g.L("\t}")
	if len(svc.IncomingRoutes()) > 0 {
		g.L("\tbp.Handlers = impl.Handlers()")
	}
	if svc.Role == ir.RoleServer {
		g.L("\tif impl.OnOnline != nil {")
		g.L("\t\tbp.OnOnline = impl.OnOnline")
		g.L("\t}")
		g.L("\tif impl.OnOffline != nil {")
		g.L("\t\tbp.OnOffline = impl.OnOffline")
		g.L("\t}")
	}
	g.L("")
	g.L("\trt, err := assembly.Build(cfg, bp)")
	g.L("\tif err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("build "+svc.Name+": %w"))
	g.L("\t}")
	if svc.Role == ir.RoleServer {
		interpkg := g.Use("github.com/lucas-sw/prism/pkg/interaction")
		g.L("\t// 服务端定向推送：按设备身份定位连接。")
		g.L("\timpl.SetTo(func(clientID string) %s.Conn { return rt.PeerConn(clientID) })", interpkg)
	}
	g.L("")
	// 周期任务：只在发起端注册，控制流全部由运行时承担。
	for _, r := range svc.IntervalRoutes() {
		inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
		g.Use("google.golang.org/protobuf/proto")
		g.L("\t// 周期任务：每 %s 发一次 %s。", formatDur(r.Interval), r.Req)
		g.L("\tif err := rt.RegisterTasks(&%s.FuncTask{", inter)
		g.L("\t\tLabel: %s,", quote(r.Name))
		g.L("\t\tEvery: time.Duration(%d),", int64(r.Interval))
		// 请求内容：身份字段写本端稳定身份，描述字段带时间戳便于看日志。
		//
		// 这里不能无脑给所有 string 字段填时间戳：bind 字段一旦被写成
		// "ping@HH:MM:SS"，服务端注册的身份就是脏的，定向推送会全部失联。
		g.L("\t\tBuild: func() proto.Message {")
		g.L("\t\t\treq := &%s.%s{", pb, r.Req)
		for _, f := range stringFields(e.descFor(svc), r.Req) {
			if r.Bind != "" && strings.EqualFold(f, r.Bind) {
				val := r.BindValue
				if val == "" {
					val = clientID(svc)
				}
				g.L("\t\t\t\t%s: %s,", ir.GoIdent(f), quote(val))
				continue
			}
			if !descriptiveField(f) {
				continue
			}
			g.L("\t\t\t\t%s: %s + time.Now().Format(\"15:04:05\"),", ir.GoIdent(f), quote("ping@"))
		}
		g.L("\t\t\t}")
		g.L("\t\t\treturn req")
		g.L("\t\t},")
		if r.Model(svc.Role) == ir.ModelSendOnly || r.Model(svc.Role) == ir.ModelRecvOnly {
			// 单向周期任务：没有应答，直接用 Send。
			g.L("\t\tSend: func(c *%s.Context, req, _ proto.Message) error {", inter)
			if r.From == ir.RoleServer {
				g.L("\t\t\tfor _, peer := range rt.Peers() {")
				g.L("\t\t\t\t_ = rt.Egress().Send(c.Ctx(), peer, Cmd%s, req)", ir.GoIdent(r.Name))
				g.L("\t\t\t}")
				g.L("\t\t\treturn nil")
			} else {
				g.L("\t\t\treturn rt.Egress().Send(c.Ctx(), rt.ClientConn(), Cmd%s, req)", ir.GoIdent(r.Name))
			}
			g.L("\t\t},")
			g.L("\t\tOnReply: func(_ proto.Message, err error) {")
			g.L("\t\t\tif err != nil {")
			g.L("\t\t\t\tlogger.Warn(\"task failed\", \"task\", %s, \"err\", err)", quote(r.Name))
			g.L("\t\t\t\treturn")
			g.L("\t\t\t}")
			g.L("\t\t\tlogger.Info(\"sent\", \"task\", %s, \"cmd\", \"0x%02X\")", quote(r.Name), r.Cmd)
			g.L("\t\t},")
		} else {
			if r.From == ir.RoleServer {
				// 服务端周期推送：逐连接广播。
				g.L("\t\tNewResp: func() proto.Message { return &%s.%s{} },", pb, r.Resp)
				g.L("\t\tSend: func(c *%s.Context, req, resp proto.Message) error {", inter)
				g.L("\t\t\tfor _, peer := range rt.Peers() {")
				g.L("\t\t\t\t_ = rt.Egress().Call(c.Ctx(), peer, Cmd%s, req, resp)", ir.GoIdent(r.Name))
				g.L("\t\t\t}")
				g.L("\t\t\treturn nil")
				g.L("\t\t},")
			} else {
				g.L("\t\tNewResp: func() proto.Message { return &%s.%s{} },", pb, r.Resp)
				g.L("\t\tSend: func(c *%s.Context, req, resp proto.Message) error {", inter)
				g.L("\t\t\treturn rt.Egress().Call(c.Ctx(), rt.ClientConn(), Cmd%s, req, resp)", ir.GoIdent(r.Name))
				g.L("\t\t},")
			}
			g.L("\t\tOnReply: func(resp proto.Message, err error) {")
			g.L("\t\t\timpl.OnReply(Cmd%s, resp, err)", ir.GoIdent(r.Name))
			g.L("\t\t\tif err != nil {")
			g.L("\t\t\t\tlogger.Warn(\"task failed\", \"task\", %s, \"err\", err)", quote(r.Name))
			g.L("\t\t\t\treturn")
			g.L("\t\t\t}")
			g.L("\t\t\tlogger.Info(\"reply\", \"msg\", resp)")
			g.L("\t\t},")
		}
		g.L("\t}); err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("")
	}
	g.L("\tif impl.OnStart != nil {")
	g.L("\t\tif err := impl.OnStart(ctx); err != nil {")
	g.L("\t\t\treturn err")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\tif err := rt.Start(ctx); err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("start "+svc.Name+": %w"))
	g.L("\t}")
	if len(svc.IntervalRoutes()) > 0 {
		g.L("\trt.Scheduler().Resume() // 登录/拨号完成后开启周期任务")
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
	for _, svc := range sortedService(p) {
		g.UseAs(p.Module+"/gen/boot/"+svc.Name, bootAlias(svc.Name))
	}
	// 门面注入需要各服务的 api 包（p.<Service> 的实现方）。
	hasFacade := len(p.Facades) > 0
	if hasFacade {
		g.Use(p.Module + "/gen/p")
		for _, f := range p.Facades {
			g.UseAs(p.Module+"/services/"+f.Service, facadeAlias(f.Service))
		}
	}

	g.L("// Run 拉起全部服务，直到 ctx 取消或某个服务失败。")
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	if hasFacade {
		g.L("\t// 先注入跨服务门面：服务启动前 p.<Service> 必须可解析。")
		for _, f := range p.Facades {
			g.L("\tp.%s = %s.NewAPI(nil)", ir.GoIdent(f.Service), facadeAlias(f.Service))
		}
		g.L("")
	}
	g.L("\terrCh := make(chan error, %d)", len(p.Services))
	g.L("\tgo func() { errCh <- %s.Run(ctx, logger) }()", bootAlias(p.Services[0].Name))
	for _, svc := range sortedService(p)[1:] {
		g.L("\tgo func() { errCh <- %s.Run(ctx, logger) }()", bootAlias(svc.Name))
	}
	g.L("\tselect {")
	g.L("\tcase err := <-errCh:")
	g.L("\t\treturn err")
	g.L("\tcase <-ctx.Done():")
	g.L("\t\treturn nil")
	g.L("\t}")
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

// formatDur 把时长格式化成 Go 源码里的字符串字面量。
func formatDur(d time.Duration) string { return d.String() }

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

// emitHandlers 生成 gen/boot/<svc>/handlers.go：强类型 Handler 接口 + 分发胶水。
//
// 协议细节（命令号、interaction.Handler 适配、ctx.Req 断言）全部收口在这里，
// services/<svc>/handler.go 只保留强类型业务方法。
func (e BootEmitter) emitHandlers(p *ir.Project, svc ir.Service) ([]byte, bool, error) {
	incoming := svc.IncomingRoutes()
	if len(incoming) == 0 {
		return nil, false, nil
	}

	g := goFile("boot")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	g.Use("context")
	g.Use("fmt")

	// ① 强类型 Handler 接口。
	g.L("// Handler 是本服务的协议入口：方法签名由契约决定。")
	g.L("type Handler interface {")
	for _, r := range incoming {
		if r.Model(svc.Role) == ir.ModelSendOnly || r.Model(svc.Role) == ir.ModelRecvOnly {
			g.L("\t%s(ctx context.Context, req *%s.%s) error", r.Name, pb, r.Req)
			continue
		}
		g.L("\t%s(ctx context.Context, req *%s.%s) (*%s.%s, error)", r.Name, pb, r.Req, pb, r.Resp)
	}
	g.L("}")
	g.L("")

	// ② 分发胶水：命令号 → interaction.Handler，含类型断言。
	g.L("// Handlers 把强类型 Handler 适配成命令号分发表。")
	g.L("func Handlers(h Handler) map[uint32]%s.Handler {", inter)
	g.L("\tm := map[uint32]%s.Handler{}", inter)
	for _, r := range incoming {
		g.L("\tm[Cmd%s] = func(c *%s.Context) error {", ir.GoIdent(r.Name), inter)
		g.L("\t\treq, ok := c.Req.(*%s.%s)", pb, r.Req)
		g.L("\t\tif !ok {")
		g.L("\t\t\treturn fmt.Errorf(\"unexpected request for %s\")", r.Req)
		g.L("\t\t}")
		if r.Model(svc.Role) == ir.ModelSendOnly || r.Model(svc.Role) == ir.ModelRecvOnly {
			g.L("\t\treturn h.%s(c.Ctx(), req)", r.Name)
		} else {
			// resp 与 err 同时非空时必须回包：业务可能返回带错误码的应答。
			g.L("\t\tres, err := h.%s(c.Ctx(), req)", r.Name)
			g.L("\t\tc.Resp = res")
			g.L("\t\tif err != nil {")
			g.L("\t\t\tc.Err = err")
			g.L("\t\t}")
			g.L("\t\treturn err")
		}
		g.L("\t}")
	}
	g.L("\treturn m")
	g.L("}")

	src, err := g.Bytes()
	if err != nil {
		return nil, false, err
	}
	return src, true, nil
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
	g.L("\tpkt := &%s.%s{}", pb, msg)
	g.L("\tif err := proto.Unmarshal(frame, pkt); err != nil {")
	g.L("\t\treturn %s.Envelope{}, err", sess)
	g.L("\t}")
	g.L("\tenv := %s.Envelope{ReqID: uint32(pkt.GetSeq()), Raw: pkt}", sess)
	g.L("\tswitch body := pkt.Body.(type) {")
	for _, b := range branches {
		g.L("\tcase *%s.%s_%s:", pb, msg, ir.GoIdent(b.msg))
		g.L("\t\tenv.Cmd = 0x%02X", b.number)
		g.L("\t\tenv.Body.Msg = body.%s", ir.GoIdent(b.msg))
		g.L("\t\tif raw, err := proto.Marshal(body.%s); err == nil {", ir.GoIdent(b.msg))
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
	g.L("\tpkt := &%s.%s{Seq: uint64(env.ReqID)}", pb, msg)
	g.L("\tmsg := envelopeMessage(env)")
	g.L("\tif msg == nil {")
	g.L("\t\treturn nil, fmt.Errorf(\"envelope: unknown cmd 0x%%02X\", env.Cmd)")
	g.L("\t}")
	g.L("\tswitch m := msg.(type) {")
	for _, b := range branches {
		g.L("\tcase *%s.%s:", pb, b.msg)
		g.L("\t\tpkt.Body = &%s.%s_%s{%s: m}", pb, msg, ir.GoIdent(b.msg), ir.GoIdent(b.msg))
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
