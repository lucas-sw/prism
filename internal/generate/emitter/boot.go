package emitter

import (
	"fmt"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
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
