package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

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
	g.L("// 规则来源：由 prism generate 按契约 bind = %q / bind_method = %q 生成。", r.Bind, r.BindMethod)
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
// 生成内容见 boot_run.go：Service / DefaultConfig / New / NewWithConfig /
// Start / Shutdown / Run。Run 是薄封装，行为与旧版一致。
