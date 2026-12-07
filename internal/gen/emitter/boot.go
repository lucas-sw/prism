package emitter

import (
	"fmt"
	"time"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/codegen"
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
	pb := g.Use(ProtoModule(p))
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

	g.L("// Decode 按命令号解析载荷。")
	g.L("func (Protocol) Decode(cmd uint32, payload []byte) (proto.Message, error) {")
	g.L("\tmsg := %s.NewMessage(cmd)", pb)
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

	g.L("// Seq 返回请求的流水号。")
	g.L("//")
	g.L("// cmd32 的关联号在头部、envelope 的在信封里，均由会话层/config 处理；")
	g.L("// cmd16 需要载荷级提取，由 run.go 注册的 SetExtractor 承担。")
	g.L("func (Protocol) Seq(cmd uint32, msg proto.Message) uint64 {")
	if f := seqFieldOf(svc); f != "" {
		g.L("\tswitch m := msg.(type) {")
		for _, r := range outgoingWithSeq(svc) {
			g.L("\tcase *%s.%s:", pb, r.Req)
			g.L("\t\treturn uint64(m.Get%s())", ir.GoIdent(f))
		}
		g.L("\t}")
	}
	g.L("\treturn 0")
	g.L("}")
	g.L("")
	g.L("// Framing 返回线格式名。")
	g.L("func (Protocol) Framing() string { return %s }", quote(svc.Codec.Type))

	return g.Bytes()
}

// emitBind 生成 bind.go：登录身份提取。
func emitBind(p *ir.Project, svc ir.Service) ([]byte, error) {
	r, _ := svc.BindRoute()
	g := goFile("boot")
	pb := g.Use(ProtoModule(p))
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
	svcPkg := g.Use(p.Module + "/services/" + svc.Name)
	pb := ""
	if _, hasTask := svc.IntervalRoute(); hasTask {
		pb = g.Use(ProtoModule(p))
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
	if fns := seqExtractors(svc, e.descFor(svc)); len(fns) > 0 {
		sess := g.UseAs("github.com/lucas-sw/prism/pkg/session", "sess")
		g.L("\t// 载荷级流水号：cmd16 的帧头不带 seq，由提取器从 protobuf 字段扫描。")
		g.L("\tbp.SetupPeer = func(peer *%s.Peer) {", sess)
		for _, fn := range fns {
			g.L("\t\tpeer.SetExtractor(Cmd%s, func(b []byte) (uint64, bool) { return %s.ScanVarintField(b, %d) })", fn.name, sess, fn.number)
			if fn.hasResp {
				g.L("\t\tpeer.SetExtractor(Cmd%sAns, func(b []byte) (uint64, bool) { return %s.ScanVarintField(b, %d) })", fn.name, sess, fn.respNumber)
			}
		}
		g.L("\t}")
	}
	if len(svc.IncomingRoutes()) > 0 {
		g.L("\tbp.Handlers = Handlers(impl)")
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
	g.L("")
	// 周期任务：只在发起端注册，控制流全部由运行时承担。
	if r, ok := svc.IntervalRoute(); ok && r.From == svc.Role {
		inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
		g.Use("google.golang.org/protobuf/proto")
		g.L("\t// 周期任务：每 %s 发一次 %s。", formatDur(r.Interval), r.Req)
		g.L("\tif err := rt.RegisterTasks(&%s.FuncTask{", inter)
		g.L("\t\tLabel: %s,", quote(r.Name))
		g.L("\t\tEvery: time.Duration(%d),", int64(r.Interval))
		// 请求里带上可见内容与递增流水号，便于从日志确认收发。
		g.L("\t\tBuild: func() proto.Message {")
		g.L("\t\t\treq := &%s.%s{", pb, r.Req)
		for _, f := range stringFields(e.descFor(svc), r.Req) {
			g.L("\t\t\t\t%s: %s + time.Now().Format(\"15:04:05\"),", ir.GoIdent(f), quote("ping@"))
		}
		if f := seqFieldOf(svc); f != "" {
			g.L("\t\t\t\t%s: uint64(time.Now().Unix()),", ir.GoIdent(f))
		}
		g.L("\t\t\t}")
		g.L("\t\t\treturn req")
		g.L("\t\t},")
		g.L("\t\tNewResp: func() proto.Message { return &%s.%s{} },", pb, r.Resp)
		g.L("\t\tSend: func(c *%s.Context, req, resp proto.Message) error {", inter)
		g.L("\t\t\tvar conn interaction.Conn = rt.ClientConn()")
		g.L("\t\t\treturn rt.Egress().Call(c.Ctx(), conn, Cmd%s, req, resp)", ir.GoIdent(r.Name))
		g.L("\t\t},")
		g.L("\t\tOnReply: func(resp proto.Message, err error) {")
		g.L("\t\t\tif err != nil {")
		g.L("\t\t\t\tlogger.Warn(\"task failed\", \"task\", %s, \"err\", err)", quote(r.Name))
		g.L("\t\t\t\treturn")
		g.L("\t\t\t}")
		g.L("\t\t\tlogger.Info(\"reply\", \"msg\", resp)")
		g.L("\t\t},")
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
	if r, ok := svc.IntervalRoute(); ok && r.From == svc.Role {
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

// seqFn 是一条请求的载荷级流水号提取器。
type seqFn struct {
	name       string
	number     int32
	hasResp    bool
	respNumber int32
}

// seqFieldOf 返回服务的全局流水号字段名。
func seqFieldOf(svc ir.Service) string {
	if svc.Seq != "" {
		return svc.Seq
	}
	for _, r := range svc.Routes {
		if r.Seq != "" {
			return r.Seq
		}
	}
	return ""
}

// outgoingWithSeq 返回本端发起、且声明了流水号字段的路由。
func outgoingWithSeq(svc ir.Service) []ir.Route {
	var out []ir.Route
	for _, r := range svc.OutgoingRoutes() {
		if r.Seq != "" && !r.Unary() {
			out = append(out, r)
		}
	}
	return out
}

// seqExtractors 返回需要注册 SetExtractor 的命令。
//
// cmd32 的 seq 在头部、envelope 的信封携带，均不需要载荷级提取。
func seqExtractors(svc ir.Service, desc *codec.ProtoDesc) []seqFn {
	if svc.Codec.Type == "cmd32" || svc.Codec.Type == "envelope" || desc == nil {
		return nil
	}
	var out []seqFn
	for _, r := range svc.Routes {
		if r.Unary() || r.Seq == "" {
			continue
		}
		md, ok := desc.Messages[r.Req]
		if !ok {
			continue
		}
		f, ok := md.Field(r.Seq)
		if !ok {
			continue
		}
		fn := seqFn{name: ir.GoIdent(r.Name), number: f.Number}
		// 应答里同名字段：接收应答方据此还原等待键。
		if rmd, ok := desc.Messages[r.Resp]; ok {
			if rf, ok := rmd.Field(r.Seq); ok {
				fn.hasResp = true
				fn.respNumber = rf.Number
			}
		}
		out = append(out, fn)
	}
	return out
}

var _ = codegen.NewGoFile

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
	pb := g.Use(ProtoModule(p))
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	g.Use("context")
	g.Use("fmt")

	// ① 强类型 Handler 接口。
	g.L("// Handler 是本服务的协议入口：方法签名由契约决定。")
	g.L("type Handler interface {")
	for _, r := range incoming {
		if r.Unary() {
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
		if r.Unary() {
			g.L("\t\treturn h.%s(c.Ctx(), req)", r.Name)
		} else {
			g.L("\t\tres, err := h.%s(c.Ctx(), req)", r.Name)
			g.L("\t\tif err != nil {")
			g.L("\t\t\tc.Err = err")
			g.L("\t\t\treturn err")
			g.L("\t\t}")
			g.L("\t\tc.Resp = res")
			g.L("\t\treturn nil")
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
	pb := g.Use(ProtoModule(p))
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
	g.L("\tmsg := %s.NewMessage(env.Cmd)", pb)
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
