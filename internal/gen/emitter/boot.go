package emitter

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// BootEmitter 生成 app/boot：编解码装配、路由分发与启停编排。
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
	out = append(out, Artifact{Path: "app/boot/boot.go", Content: entry, Policy: Overwrite})
	return out, nil
}

// emitService 生成单个服务的 boot 包。
func (e BootEmitter) emitService(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "app/boot/" + svc.Name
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
	//
	// 契约写了 [codec] file = "..." 时由业务接管：这里只生成一个适配器，
	// 调用业务文件的 EnvelopeCodec()——生成器不再覆盖它。
	if custom := customCodecImport(p, svc); custom != "" {
		adapter, err := emitCodecAdapter(svc, custom)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/envelope.go", Content: adapter, Policy: Overwrite})
	} else if env, ok, err := e.emitEnvelope(p, svc); err != nil {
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
	g.Use("errors")
	g.Use("reflect")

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
	g.L("\t\treturn nil, unknownCmd(cmd)")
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

	g.L("// unknownCmd 构造「未知命令号」错误。")
	g.L("func unknownCmd(cmd uint32) error {")
	g.L("\treturn errors.New(\"unknown command 0x\" + hexCmd(cmd))")
	g.L("}")
	g.L("")
	g.L("// errUnknownBody 表示信封里出现了无法识别的 body。")
	g.L("func errUnknownBody(body any) error {")
	g.L("\treturn errors.New(\"envelope: unknown body \" + describe(body))")
	g.L("}")
	g.L("")
	g.L("// errCannotEncode 表示载荷无法编回信封。")
	g.L("func errCannotEncode(msg any) error {")
	g.L("\treturn errors.New(\"envelope: cannot encode \" + describe(msg))")
	g.L("}")
	g.L("")
	g.L("// describe 返回载荷的类型名，用于错误信息。")
	g.L("func describe(v any) string {")
	g.L("\tif v == nil {")
	g.L("\t\treturn \"<nil>\"")
	g.L("\t}")
	g.L("\tif m, ok := v.(proto.Message); ok {")
	g.L("\t\treturn string(m.ProtoReflect().Descriptor().Name())")
	g.L("\t}")
	g.L("\treturn reflect.TypeOf(v).String()")
	g.L("}")
	g.L("")
	g.L("// hexCmd 把命令号格式化成 0A 这样的短串（错误信息用）。")
	g.L("func hexCmd(cmd uint32) string {")
	g.L("\tconst digits = \"0123456789ABCDEF\"")
	g.L("\tif cmd <= 0xF {")
	g.L("\t\treturn string([]byte{digits[cmd]})")
	g.L("\t}")
	g.L("\tb := make([]byte, 0, 8)")
	g.L("\tfor i := 28; i >= 0; i -= 4 {")
	g.L("\t\tn := (cmd >> uint(i)) & 0xF")
	g.L("\t\tif len(b) == 0 && n == 0 {")
	g.L("\t\t\tcontinue")
	g.L("\t\t}")
	g.L("\t\tb = append(b, digits[n])")
	g.L("\t}")
	g.L("\treturn string(b)")
	g.L("}")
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
	if f, ok := bindFieldOf(desc, svc, r); ok && !strings.EqualFold(f.Type, "string") {
		// 数值身份统一转十进制字符串：契约里写 terminal_id = 7，
		// 运行时 ClientID 就是 "7"，与 ServiceConfig.ClientID 的写法一致。
		g.Use("strconv")
		if strings.HasPrefix(strings.ToUpper(f.Type), "UINT") || strings.HasPrefix(strings.ToUpper(f.Type), "FIXED") {
			g.L("\treturn strconv.FormatUint(uint64(req.Get%s()), 10)", ir.GoIdent(r.Bind))
		} else {
			g.L("\treturn strconv.FormatInt(int64(req.Get%s()), 10)", ir.GoIdent(r.Bind))
		}
	} else {
		g.L("\treturn req.Get%s()", ir.GoIdent(r.Bind))
	}
	g.L("}")

	return g.Bytes()
}

// bindFieldOf 返回 bind 指向的字段定义。
func bindFieldOf(desc *codec.ProtoDesc, svc ir.Service, r ir.Route) (codec.Field, bool) {
	if desc == nil {
		return codec.Field{}, false
	}
	m, ok := desc.Messages[r.Req]
	if !ok {
		return codec.Field{}, false
	}
	return m.Field(r.Bind)
}

// bindableType 判断该字段能否作为连接身份。
//
// string 直接可用；整数转十进制字符串（terminalId 这类线上地址就是整数）。
func bindableType(t string, repeated bool) bool {
	if repeated {
		return false
	}
	switch t {
	case "STRING", "INT32", "SINT32", "SFIXED32", "UINT32", "FIXED32",
		"INT64", "SINT64", "SFIXED64", "UINT64", "FIXED64":
		return true
	}
	return false
}

// checkBindField 校验 bind 指向的字段存在且能转成 ClientID。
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
	if !bindableType(f.Type, f.Repeated) {
		return fmt.Errorf("[bind] bind 字段 %s.%s 的类型是 %s，无法转成身份字符串 -> Hint: 用 string 或整数标量",
			r.Req, r.Bind, strings.ToLower(f.Type))
	}
	return nil
}

// emitRun 生成 run.go：装配与启停。
//
// 业务侧只认 context.Context + Handler 上的依赖：cache / db / 连接 / 出站能力都在那里，
// 生成代码不再往 Handler 上注入任何字段，也没有生命周期钩子。
func (e BootEmitter) emitRun(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("boot")
	svcPkg := g.Use(p.Module + "/services/" + svc.Name + "/handler")
	storePkg := g.Use(p.Module + "/services/" + svc.Name + "/store")
	g.Use("github.com/lucas-sw/prism/pkg/assembly")
	frame := g.UseAs("github.com/lucas-sw/prism/pkg/frame", "pframe")
	pnet := g.UseAs("github.com/lucas-sw/prism/pkg/net", "pnet")
	interpkg := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	g.Use("context")
	g.Use("fmt")
	g.Use("log/slog")
	g.Use("time")
	// 客户端有一次性任务（登录）时，断线重拨后需要重新登录。
	needReconnect := svc.Role == ir.RoleClient && len(svc.OnceRoutes()) > 0
	// 首次连接登录失败是否重试：取决于是否启用了重连循环。
	canRetryLogin := svc.Role == ir.RoleClient && svc.Reconnect > 0
	if needReconnect {
		g.Use("github.com/lucas-sw/prism/pkg/session")
	}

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
		g.L("// ready 在监听成功后关闭：pkg/launcher 据此先起 server、再起依赖它的 client。")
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
	g.L("\tvar rt *assembly.Runtime")
	g.L("\tvar err error")
	g.L("")
	g.L("\t// runOnce 执行一次性任务（登录属于这里）：跑完才放开周期任务。")
	g.L("\trunOnce := func(base context.Context) error {")
	g.L("\t\tfor _, fn := range impl.Once() {")
	g.L("\t\t\tc := %s.NewContext(%s.WithScheduler(base, rt.Scheduler()), nil, \"\", 0, 0, nil)", interpkg, interpkg)
	g.L("\t\t\tif err := fn(c); err != nil {")
	g.L("\t\t\t\treturn err")
	g.L("\t\t\t}")
	g.L("\t\t}")
	g.L("\t\treturn nil")
	g.L("\t}")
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
	if svc.Role == ir.RoleServer {
		g.L("\t\tOnListen: func(string) { readyOnce.Do(func() { close(readyCh) }) },")
	}
	g.L("\t}")
	g.L("\t// Setup 只做资源装配：store 是单例，在这里 Init 一次。")
	g.L("\tbp.Setup = func(rt *assembly.Runtime) (map[uint32]%s.Handler, error) {", interpkg)
	g.L("\t\tif err := %s.Init(%s.Config{", storePkg, storePkg)
	if svc.DB.Enabled || len(p.SQL[svc.Name]) > 0 {
		g.L("\t\t\tDSN: %s,", quote(dbDSN(svc)))
		g.L("\t\t\tMigrate:  true,")
	} else {
		g.L("\t\t\tDSN: \"\",")
	}
	if svc.Cache.Enabled {
		g.L("\t\t\tCache: %s.NewCache(),", storePkg)
	}
	g.L("\t\t}); err != nil {")
	g.L("\t\t\treturn nil, fmt.Errorf(%s, err)", quote("init store "+svc.Name+": %w"))
	g.L("\t\t}")
	g.L("\t\trt.OnClose(func() error { return %s.Close() })", storePkg)
	if fp := svc.FileProxy; fp.Enabled {
		fpPkg := g.Use("github.com/lucas-sw/prism/pkg/fileproxy")
		g.L("\t\t// 文件代理：随服务启动，别的板子可来拉包；OTA 下载走它。")
		g.L("\t\tfp, err := %s.Start(%s.Config{", fpPkg, fpPkg)
		g.L("\t\t\tAddr:            %s,", quote(fp.Addr))
		if fp.SelfAddr != "" {
			g.L("\t\t\tSelfAddr:        %s,", quote(fp.SelfAddr))
		}
		if fp.OSS != "" {
			g.L("\t\t\tOSSBase:         %s,", quote(fp.OSS))
		}
		if fp.USBDir != "" {
			g.L("\t\t\tUSBDir:          %s,", quote(fp.USBDir))
		}
		g.L("\t\t\tCacheDir:        %s,", quote(fp.CacheDir))
		g.L("\t\t\tMaxSizeMB:       %d,", fp.MaxSizeMB)
		g.L("\t\t\tDownloadTimeout: %s,", durLit(fp.DownloadTimeout))
		if fp.OSSSign != "" {
			g.L("\t\t\tOSSSign:         %s.SignMode(%s),", fpPkg, quote(fp.OSSSign))
		}
		if fp.OSSRegion != "" {
			g.L("\t\t\tOSSRegion:       %s,", quote(fp.OSSRegion))
		}
		if fp.OSSAK != "" {
			g.L("\t\t\tOSSAK:           %s,", quote(fp.OSSAK))
			g.L("\t\t\tOSSSK:           %s,", quote(fp.OSSSK))
		}
		if fp.OSSTLSCA != "" {
			g.L("\t\t\tOSSTLSCA:        %s,", quote(fp.OSSTLSCA))
		}
		if fp.OSSTLSClientCert != "" {
			g.L("\t\t\tOSSTLSClientCert: %s,", quote(fp.OSSTLSClientCert))
			g.L("\t\t\tOSSTLSClientKey:  %s,", quote(fp.OSSTLSClientKey))
		}
		g.L("\t\t})")
		g.L("\t\tif err != nil {")
		g.L("\t\t\treturn nil, fmt.Errorf(%s, err)", quote("start fileproxy "+svc.Name+": %w"))
		g.L("\t\t}")
		g.L("\t\trt.OnClose(func() error { return fp.Close(context.Background()) })")
		g.L("\t\tlogger.Info(\"fileproxy\", \"addr\", fp.Addr(), \"base\", fp.BaseURL())")
		g.L("")
	}
	g.L("\t\timpl = %s.New(rt.Egress(), func() %s.Conn { return rt.ClientConn() })", svcPkg, interpkg)
	if svc.Role == ir.RoleServer {
		g.L("\t\timpl.SetClients(func(id string) %s.Conn { return rt.PeerConn(id) })", interpkg)
	}
	if needsTimer(svc) {
		g.L("\t\timpl.SetTimerSource(rt.Scheduler().SetInterval)")
	}
	g.L("\t\treturn impl.Handlers(), nil")
	g.L("\t}")
	if needReconnect {
		g.L("\t// 断线重拨后重新登录：一次性的 Login 先跑，周期任务再继续。")
		g.L("\tbp.OnReconnect = func(ctx context.Context, _ *session.Peer) error {")
		g.L("\t\trt.Scheduler().Pause()")
		g.L("\t\tif err := runOnce(ctx); err != nil {")
		g.L("\t\t\treturn err")
		g.L("\t\t}")
		g.L("\t\trt.Scheduler().Resume()")
		g.L("\t\treturn nil")
		g.L("\t}")
	}
	g.L("")
	g.L("\trt, err = assembly.Build(cfg, bp)")
	g.L("\tif err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("build "+svc.Name+": %w"))
	g.L("\t}")
	g.L("\tRuntime = rt")
	g.L("\tdefer func() { Runtime = nil }()")
	if serviceHasPublic(p, svc.Name) {
		apiPkg := g.Use(svc.Pkg(p.Module))
		svcAlias := g.UseAs(p.Module+"/app/service", facadeAlias(""))
		g.L("\t%s.%s = %s.NewAPI(impl)", svcAlias, ir.GoIdent(svc.Name), apiPkg)
	}
	g.L("")
	g.L("\t// 调度器先暂停：一次性任务跑完再放开，保证登录先于周期发送。")
	g.L("\trt.Scheduler().Pause()")
	g.L("\tif err := rt.RegisterTasks(impl.Tasks()...); err != nil {")
	g.L("\t\treturn err")
	g.L("\t}")
	g.L("\tif err := rt.Start(ctx); err != nil {")
	g.L("\t\treturn fmt.Errorf(%s, err)", quote("start "+svc.Name+": %w"))
	g.L("\t}")
	g.L("")
	g.L("\tif err := runOnce(ctx); err != nil {")
	if canRetryLogin {
		g.L("\t\t// 登录失败（对端未就绪、被拒、超时）：断开当前连接交给重连循环，")
		g.L("\t\t// 退避重拨后会再跑一次 Once；周期任务保持暂停。")
		g.L("\t\trt.Scheduler().Pause()")
		g.L("\t\tif invErr := rt.Invalidate(ctx); invErr != nil {")
		g.L("\t\t\tlogger.Warn(%s, \"err\", err, \"invalidate\", invErr)", quote("login failed, wait for reconnect"))
		g.L("\t\t} else {")
		g.L("\t\t\tlogger.Warn(%s, \"err\", err)", quote("login failed, wait for reconnect"))
		g.L("\t\t}")
	} else {
		g.L("\t\treturn fmt.Errorf(%s, err)", quote("run once tasks "+svc.Name+": %w"))
	}
	g.L("\t} else {")
	// 服务端有登录绑定时，由第一台设备 bind 成功后再放开周期任务。
	if !(svc.Role == ir.RoleServer && svc.HasBind()) {
		g.L("\t\t// 一次性任务成功：放开周期任务。")
		g.L("\t\trt.Scheduler().Resume()")
	}
	g.L("\t}")
	g.L("")
	g.L("\tdefer func() {")
	g.L("\t\ts, cancel := context.WithTimeout(context.Background(), 3*time.Second)")
	g.L("\t\tdefer cancel()")
	g.L("\t\t_ = rt.Shutdown(s)")
	g.L("\t}()")
	g.L("")
	g.L("\t<-ctx.Done()")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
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

// customCodecImport 返回自写 codec 的导入路径；未声明时返回空串。
//
// 契约里写 [codec] file = "codec.go"（相对 proto 目录），
// 生成的 boot 包按 app/pb/<stem> 的同一套规则推导包路径。
func customCodecImport(p *ir.Project, svc ir.Service) string {
	if svc.Codec.Custom == "" {
		return ""
	}
	dir := filepath.Dir(svc.Codec.Custom)
	rel, ok := strings.CutPrefix(dir, svc.ProtoDir)
	if !ok || strings.Contains(rel, "..") {
		return ""
	}
	rel = strings.Trim(strings.TrimPrefix(filepath.ToSlash(rel), "/"), "/")
	// 自写 codec 放在 proto 目录里（与 .proto 同级或其子目录），
	// 导入路径按工程根算：<module>/proto/<group>/[<sub>]。
	rootRel, err := filepath.Rel(p.Root, dir)
	if err != nil || strings.HasPrefix(rootRel, "..") {
		return ""
	}
	pkg := p.Module + "/" + strings.Trim(filepath.ToSlash(rootRel), "/")
	return pkg
}

// emitCodecAdapter 生成 envelope.go 适配器：把控制权交给业务实现。
func emitCodecAdapter(svc ir.Service, importPath string) ([]byte, error) {
	g := goFile("boot")
	custom := g.Use(importPath)
	sess := g.Use("github.com/lucas-sw/prism/pkg/session")
	g.L("// EnvelopeCodec 返回业务自写的信封编解码器。")
	g.L("//")
	g.L("// 契约声明了 [codec] file，因此本文件只做转发：字段填充、")
	g.L("// 命令号与终端的对应关系全部由 %s 负责。", importPath)
	g.L("func EnvelopeCodec() %s.EnvelopeCodec { return %s.EnvelopeCodec() }", sess, custom)
	return g.Bytes()
}

// emitBootEntry 生成 app/boot/boot.go：按契约拉起全部服务。
func emitBootEntry(p *ir.Project) ([]byte, error) {
	g := goFile("boot")
	g.Use("context")
	g.Use("log/slog")
	g.Use("os")
	g.UseAs("github.com/lucas-sw/prism/pkg/launcher", "launcher")
	for _, svc := range sortedService(p) {
		g.UseAs(p.Module+"/app/boot/"+svc.Name, bootAlias(svc.Name))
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
	facadePkg := ""
	if len(handFacades) > 0 {
		facadePkg = g.UseAs(p.Module+"/app/service", facadeAlias(""))
		for _, f := range handFacades {
			g.UseAs(p.Module+"/services/"+f.Service, facadeAlias(f.Service))
		}
	}

	g.L("// RegisterAll 注入手写门面并注册全部服务。")
	g.L("//")
	g.L("// 顺序不在这里决定：pkg/launcher 按 order → 角色（server 先）→ 名字排序，")
	g.L("// 并在 server 就绪（Ready 关闭）后才拉起下一个服务。")
	g.L("func RegisterAll() {")
	if len(handFacades) > 0 {
		g.L("\t// 手写门面：服务启动前注入，保证 p.<Service> 可解析。")
		g.L("\t// 参数个数按 api.go 里 NewAPI 的实际签名生成，不再盲注 nil。")
		for _, f := range handFacades {
			switch f.NewAPIArgs {
			case 0:
				g.L("\t%s.%s = %s.NewAPI()", facadePkg, ir.GoIdent(f.Service), facadeAlias(f.Service))
			case 1:
				g.L("\t%s.%s = %s.NewAPI(nil)", facadePkg, ir.GoIdent(f.Service), facadeAlias(f.Service))
			default:
				// 签名未知或参数多于 1 个：交给业务自己在 main 里注入。
			}
		}
		g.L("")
	}
	for _, svc := range sortedService(p) {
		g.L("\tlauncher.Register(launcher.Spec{")
		g.L("\t\tName: %s, Role: %s, Order: %d,", quote(svc.Name), quote(string(svc.Role)), svc.Order)
		g.L("\t\tRun: %s.Run, Ready: %s.Ready(),", bootAlias(svc.Name), bootAlias(svc.Name))
		g.L("\t})")
	}
	g.L("}")
	g.L("")
	g.L("// Run 拉起注册的服务：默认全部，可用 -services=a,b 或 PRISM_SERVICES 只起一部分。")
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\tRegisterAll()")
	g.L("\treturn launcher.Run(ctx, logger, launcher.Only(launcher.ServicesFromArgs(os.Args[1:])...))")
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

// dbDSN 返回本服务的数据库文件路径。
func dbDSN(svc ir.Service) string {
	if svc.DB.Enabled && svc.DB.DSN != "" {
		return svc.DB.DSN
	}
	return "data/" + svc.Name + ".db"
}

// clientID 给 client 服务一个默认身份。
func clientID(svc ir.Service) string {
	if svc.Role == ir.RoleClient {
		return svc.Name + "-001"
	}
	return ""
}

// bootAlias 返回 app/boot/<svc> 的 import 别名。
func bootAlias(name string) string {
	return "svc" + ir.GoIdent(name)
}

// facadeAlias 返回 services/<svc> 的 import 别名；name 为空时返回门面包的别名。
func facadeAlias(name string) string {
	if name == "" {
		return "facade"
	}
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

// emitEnvelope 生成 app/boot/<svc>/envelope.go：信封 codec。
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
	g.L("\t\treturn %s.Envelope{}, errUnknownBody(body)", sess)
	g.L("\t}")
	g.L("\treturn env, nil")
	g.L("}")
	g.L("")
	g.L("// Encode 把 Envelope 编回整帧。")
	g.L("func (envelopeCodec) Encode(env %s.Envelope) ([]byte, error) {", sess)
	g.L("\tpkt := &%s.%s{Seq: uint64(env.ReqID)}", pb, ir.GoIdent(msg))
	g.L("\tmsg := envelopeMessage(env)")
	g.L("\tif msg == nil {")
	g.L("\t\treturn nil, unknownCmd(env.Cmd)")
	g.L("\t}")
	g.L("\tswitch m := msg.(type) {")
	for _, b := range branches {
		g.L("\tcase *%s.%s:", pb, ir.GoIdent(b.msg))
		g.L("\t\tpkt.Body = &%s.%s_%s{%s: m}", pb, ir.GoIdent(msg), ir.GoIdent(b.field), ir.GoIdent(b.field))
	}
	g.L("\tdefault:")
	g.L("\t\treturn nil, errCannotEncode(msg)")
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
