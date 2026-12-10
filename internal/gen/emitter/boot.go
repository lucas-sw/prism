package emitter

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/codegen"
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
	out = append(out, Artifact{Path: "internal/boot/z_boot.go", Content: entry, Policy: Overwrite})
	return out, nil
}

// emitService 生成单个服务的 boot 包。
func (e BootEmitter) emitService(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "internal/boot/" + svc.Name
	var out []Artifact

	// ① codec.go：命令表 + Matcher + Codec（由驱动产出固定部分，此处补 Protocol）。
	codecFile, err := e.emitCodecFile(p, svc)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/z_codec.go", Content: codecFile, Policy: Overwrite})

	// ② bind.go：登录绑定 + 身份防呆（仅声明了 bind 的服务）。
	//
	// 每次覆盖而不是首次生成：这里全是路由声明决定的内容，
	// 用户改了 bind / bind_method 必须立即生效；业务自定义校验
	// 由契约的 bind_method 与 assembly.RegisterLoginBind 承载。
	if svc.HasBind() {
		bindFile, err := emitBind(p, svc, e.descFor(svc))
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/z_bind.go", Content: bindFile, Policy: Overwrite})
	}

	// ③ 分发胶水已由 services/<svc>/handler/z_handler.go 承担（见 SkeletonEmitter）。

	// ④ frame.go：自定义线格式适配器（仅 codec = "custom"）。
	//
	// 内置 cmd16 / cmd32 直接映射到 pkg/wire 的预设，不需要额外文件；
	// 私有协议由业务实现 wire.CodecFactory，这里只做转发。
	if svc.Codec.Type == "custom" {
		importPath := customCodecImport(p, svc)
		if importPath == "" {
			return nil, fmt.Errorf("[codec:custom] %s: file 必须位于工程内 -> Hint: 写相对契约目录的路径", svc.Name)
		}
		adapter, err := emitFrameAdapter(svc, importPath)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/z_frame.go", Content: adapter, Policy: Overwrite})
	}

	// ⑤ run.go：启停编排。
	runFile, err := e.emitRun(p, svc)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/z_run.go", Content: runFile, Policy: Overwrite})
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
	g.L("//")
	g.L("// 这里只负责「取值」，不判断合法性：缺失与非法一律由")
	g.L("// installLoginBind 装的校验器拒绝，避免两处规则各说各话。")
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
	g.L("")
	emitInstallLoginBind(p, g, svc, r, desc)

	return g.Bytes()
}

// emitInstallLoginBind 生成「安装身份校验器」的 init。
//
// 防呆的落点：
//   - 框架内置 assembly.BindDeviceID 负责空值 / 不可打印 / 超长，
//     并把错误做成带 Hint 的 ErrInvalidDeviceID；
//   - 契约 bind_method 指定的规则在这里展开成具体的正则校验；
//   - 业务还可再追加规则（assembly.RegisterLoginBind 覆盖），生成物不阻止。
func emitInstallLoginBind(p *ir.Project, g *codegen.GoFile, svc ir.Service, r ir.Route, desc *codec.ProtoDesc) {
	asm := g.Use("github.com/lucas-sw/prism/pkg/assembly")
	pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	g.L("// 登录身份防呆：身份缺失或非法时登录失败（回包失败并断开），不再静默跳过绑定。")
	g.L("//")
	g.L("// 规则来源：由 prism gen 按契约 bind = %q / bind_method = %q 生成。", r.Bind, r.BindMethod)
	g.L("func init() {")
	if rule := strings.TrimSpace(r.BindMethod); rule != "" && ir.BindRulePattern(rule) != "" {
		g.Use("fmt")
		g.Use("regexp")
		g.L("\tpattern := regexp.MustCompile(%s)", quote(ir.BindRulePattern(rule)))
		g.L("\t%s.RegisterLoginBind(%s.BindDeviceID(", asm, asm)
		g.L("\t\t%s.WithBindField(%s),", asm, quote(r.Bind))
		g.L("\t\t%s.WithBindCheck(func(id string) error {", asm)
		g.L("\t\t\tif !pattern.MatchString(id) {")
		g.L("\t\t\t\treturn fmt.Errorf(%s, id)", quote(ir.BindRuleDescription(rule)+"；收到 "+"%q"))
		g.L("\t\t\t}")
		g.L("\t\t\treturn nil")
		g.L("\t\t}),")
		g.L("\t))")
	} else {
		g.L("\t%s.RegisterLoginBind(%s.BindDeviceID(%s.WithBindField(%s)))", asm, asm, asm, quote(r.Bind))
	}
	emitRegisterLoginReject(g, asm, pb, r, desc)
	g.L("}")
}

// emitRegisterLoginReject 生成失败应答的构造器。
//
// 登录被拒时客户端只看到连接消失，等于没收到「为什么」。
// 这里按应答消息的实际字段（ok / reason / msg / error）填值：
// 字段不存在就跳过，保证换了应答结构也照样能编译。
func emitRegisterLoginReject(g *codegen.GoFile, asm, pb string, r ir.Route, desc *codec.ProtoDesc) {
	if r.Resp == "" || !r.HasResp {
		return // 无应答路由：客户端本来就不等待
	}
	respMsg, ok := desc.Messages[r.Resp]
	if !ok {
		return
	}
	okField, hasOK := boolField(respMsg)
	reasonField, hasReason := stringField(respMsg, "reason", "msg", "message", "error", "err")
	if !hasOK && !hasReason {
		return // 应答里没有可表达的字段，回包也没信息量
	}
	g.L("\t// 登录被拒时把原因回给客户端（字段 %s / %s）。", fieldOrNone(okField, hasOK), fieldOrNone(reasonField, hasReason))
	g.L("\t%s.RegisterLoginReject(&%s.LoginReject{", asm, asm)
	g.L("\t\tCmd: 0x%02X,", r.RespCmd)
	g.L("\t\tNew: func() proto.Message { return &%s.%s{} },", pb, ir.GoIdent(r.Resp))
	g.L("\t\tApply: func(m proto.Message, err error) bool {")
	g.L("\t\t\tans, ok := m.(*%s.%s)", pb, ir.GoIdent(r.Resp))
	g.L("\t\t\tif !ok {")
	g.L("\t\t\t\treturn false")
	g.L("\t\t\t}")
	if hasOK {
		g.L("\t\t\tans.%s = false", ir.GoIdent(okField))
	}
	if hasReason {
		g.L("\t\t\tans.%s = err.Error()", ir.GoIdent(reasonField))
	}
	g.L("\t\t\treturn true")
	g.L("\t\t},")
	g.L("\t})")
}

// boolField 返回消息里第一个 bool 字段名。
func boolField(m *codec.Message) (string, bool) {
	for _, f := range m.Fields {
		if strings.EqualFold(f.Type, "bool") && !f.Repeated {
			return f.Name, true
		}
	}
	return "", false
}

// stringField 按优先级返回第一个命中的 string 字段名。
func stringField(m *codec.Message, prefer ...string) (string, bool) {
	for _, want := range prefer {
		for _, f := range m.Fields {
			if strings.EqualFold(f.Type, "string") && !f.Repeated && strings.EqualFold(f.Name, want) {
				return f.Name, true
			}
		}
	}
	return "", false
}

// fieldOrNone 用于注释：没有该字段时显示「无」。
func fieldOrNone(name string, ok bool) string {
	if !ok {
		return "无"
	}
	return name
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

// emitRun 生成 run.go：Service 句柄 + 启停编排。
//
// 生成内容见 bootrun.go：Service / DefaultConfig / New / NewWithConfig /
// Start / Shutdown / Run。Run 是薄封装，行为与旧版一致。
func (e BootEmitter) emitRun(p *ir.Project, svc ir.Service) ([]byte, error) {
	return e.emitRunFile(p, svc)
}

// customCodecImport 返回自写 codec 的导入路径；未声明时返回空串。
//
// 契约里写 [codec] file = "codec.go"（相对 proto 目录），
// 生成的 boot 包按 internal/pb/<stem> 的同一套规则推导包路径。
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

// emitFrameAdapter 生成 custom 线格式的适配器。
//
// 只做转发：帧边界、头部解析、校验与加解密都在业务文件里。
// 每条连接调用一次工厂，有状态协议（密钥）可创建独立实例。
func emitFrameAdapter(svc ir.Service, importPath string) ([]byte, error) {
	g := goFile("boot")
	custom := g.Use(importPath)
	wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
	g.L("// FrameWire 返回业务自写的线格式工厂（契约 codec = \"custom\"）。")
	g.L("//")
	g.L("// 每条连接调用一次：有状态协议（如协商密钥）在工厂里创建独立实例。")
	g.L("func FrameWire() %s.CodecFactory { return %s.WireCodec() }", wirePkg, custom)
	return g.Bytes()
}

// emitBootEntry 生成 internal/boot/z_boot.go：按契约拉起全部服务。
func emitBootEntry(p *ir.Project) ([]byte, error) {
	g := goFile("boot")
	g.Use("context")
	g.Use("log/slog")
	g.Use("os")
	g.UseAs("github.com/lucas-sw/prism/pkg/launcher", "launcher")
	for _, svc := range sortedService(p) {
		g.UseAs(p.Module+"/internal/boot/"+svc.Name, bootAlias(svc.Name))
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
		g.L("\t// 手写门面：服务启动前注入，保证 app.<Service> 可解析。")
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

// bootAlias 返回 internal/boot/<svc> 的 import 别名。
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
