package emitter

import (
	"strings"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件生成「按 bind 字段类型」的定向发送 API。
//
// 背景：契约里的 bind 已经声明了身份字段，也声明了它的类型。
// 再用统一的 string 做寻址有两处不舒服：
//
//   - 业务手里明明是 int32 的 terminal_id，却要自己 strconv 成字符串；
//   - 一次发给多台设备只能自己写循环，还得自己拼错误。
//
// 所以服务端在声明 bind 时，Session 的定向发送按该字段的 Go 类型生成：
// bind = "terminal_id"（int32）→ Send(ctx, []int32{1,2,3}, ...)；
// bind = "device_name"（string）→ Send(ctx, []string{"a","b"}, ...)。
// 参数名跟随字段名（terminalIds / deviceNames），类型跟随字段类型。

// bindIdentity 描述 bind 字段在 Go 侧的身份类型。
type bindIdentity struct {
	// Field 是契约里的字段名（snake_case），用于注释与参数名。
	Field string
	// GoType 是该字段的 Go 类型（string / int32 / uint32 / int64 / uint64）。
	GoType string
	// Signed 表示整数是否有符号（决定 strconv.FormatInt 还是 FormatUint）。
	Signed bool
	// Numeric 表示需要把数字转成十进制字符串再作为身份键。
	Numeric bool
	// Param 是生成的参数名（lowerCamel + s），如 terminalIds。
	Param string
	// Single 是单数参数名，如 terminalId。
	Single string
	// KeyFn 是「身份值 → 注册表键」的转换函数名。
	KeyFn string
}

// identityOf 从 bind 路由推导身份类型；未声明或类型不支持时返回 false。
func identityOf(desc *codec.ProtoDesc, svc ir.Service) (bindIdentity, bool) {
	if svc.Role != ir.RoleServer || !svc.HasBind() {
		return bindIdentity{}, false
	}
	r, ok := svc.BindRoute()
	if !ok {
		return bindIdentity{}, false
	}
	f, ok := bindFieldOf(desc, svc, r)
	if !ok {
		return bindIdentity{}, false
	}
	goType, numeric, signed, ok := bindGoType(f.Type)
	if !ok {
		return bindIdentity{}, false
	}
	single := lowerCamel(f.Name)
	return bindIdentity{
		Field:   f.Name,
		GoType:  goType,
		Signed:  signed,
		Numeric: numeric,
		Param:   single + "s",
		Single:  single,
		KeyFn:   single + "Key",
	}, true
}

// bindGoType 把 proto 标量类型映射成 Go 类型。
//
// 与 assembly 的身份规范化保持一致：数值身份统一转十进制字符串，
// string 原样（去首尾空白由框架在绑定侧完成，查询侧这里同样去一次）。
func bindGoType(t string) (goType string, numeric, signed, ok bool) {
	switch strings.ToUpper(t) {
	case "STRING":
		return "string", false, false, true
	case "INT32", "SINT32", "SFIXED32":
		return "int32", true, true, true
	case "UINT32", "FIXED32":
		return "uint32", true, false, true
	case "INT64", "SINT64", "SFIXED64":
		return "int64", true, true, true
	case "UINT64", "FIXED64":
		return "uint64", true, false, true
	}
	return "", false, false, false
}

// lowerCamel 把 snake_case 字段名转成小驼峰（terminal_id → terminalId）。
func lowerCamel(s string) string {
	parts := strings.Split(s, "_")
	var b strings.Builder
	for i, p := range parts {
		if p == "" {
			continue
		}
		if i == 0 {
			b.WriteString(strings.ToLower(p[:1]))
			b.WriteString(p[1:])
			continue
		}
		b.WriteString(strings.ToUpper(p[:1]))
		b.WriteString(p[1:])
	}
	out := b.String()
	if out == "" {
		return "id"
	}
	// 参数名不能是 Go 关键字，简单规避最常见的几个。
	switch out {
	case "type", "range", "map", "func", "var", "const", "go", "defer", "select":
		return out + "ID"
	}
	return out
}

// emitBindIdentity 生成身份转换函数（数字 → 十进制字符串）。
func emitBindIdentity(g *codegen.GoFile, id bindIdentity) {
	if !id.Numeric {
		// 字符串身份：原样使用，仅去掉首尾空白，与绑定侧保持一致。
		g.Use("strings")
		g.L("// %s 把身份值规范成注册表键（与登录绑定时一致：去掉首尾空白）。", id.KeyFn)
		g.L("func %s(id string) string { return strings.TrimSpace(id) }", id.KeyFn)
		return
	}
	g.Use("strconv")
	g.L("// %s 把身份值规范成注册表键（与登录绑定时一致：十进制字符串）。", id.KeyFn)
	if id.Signed {
		g.L("func %s(id %s) string { return strconv.FormatInt(int64(id), 10) }", id.KeyFn, id.GoType)
		return
	}
	g.L("func %s(id %s) string { return strconv.FormatUint(uint64(id), 10) }", id.KeyFn, id.GoType)
}

// emitTargetedSend 生成服务端按 bind 类型的定向发送 API。
//
// 对外只暴露两个方法：
//
//	Send(ctx, terminalIds []int32, cmd, req, resp)
//	SendNoReply(ctx, terminalIds []int32, cmd, req)
//
// 形参名与元素类型都来自契约的 bind 字段；单台发送传一个元素的切片。
// 多目标逐台串行：resp 是同一个消息实例，并发写会互相覆盖。
func emitTargetedSend(g *codegen.GoFile, inter string, id bindIdentity) {
	g.Use("errors")
	g.Use("fmt")

	emitBindIdentity(g, id)
	emitParseID(g, id)
	g.L("")

	g.L("// Send 向多台设备发请求并等待应答（逐台串行）。")
	g.L("//")
	g.L("// %s 是 bind 字段 %s 的值；单台离线不影响其余设备，", id.Param, id.Field)
	g.L("// 全部尝试完后用 errors.Join 汇总失败项。")
	g.L("func (s *Session) Send(ctx context.Context, %s []%s, cmd uint32, req, resp proto.Message) error {", id.Param, id.GoType)
	g.L("\tvar errs []error")
	g.L("\tfor _, id := range %s {", id.Param)
	g.L("\t\tconn, err := s.target(ctx, %s(id))", id.KeyFn)
	g.L("\t\tif err != nil {")
	g.L("\t\t\terrs = append(errs, fmt.Errorf(\"%s %%v: %%w\", id, err))", id.Single)
	g.L("\t\t\tcontinue")
	g.L("\t\t}")
	g.L("\t\tif err := s.h.egress.Call(ctx, conn, cmd, req, resp); err != nil {")
	g.L("\t\t\terrs = append(errs, fmt.Errorf(\"%s %%v: %%w\", id, err))", id.Single)
	g.L("\t\t}")
	g.L("\t}")
	g.L("\treturn errors.Join(errs...)")
	g.L("}")
	g.L("")

	g.L("// SendNoReply 向多台设备发单向消息（逐台串行）。")
	g.L("func (s *Session) SendNoReply(ctx context.Context, %s []%s, cmd uint32, req proto.Message) error {", id.Param, id.GoType)
	g.L("\tvar errs []error")
	g.L("\tfor _, id := range %s {", id.Param)
	g.L("\t\tconn, err := s.target(ctx, %s(id))", id.KeyFn)
	g.L("\t\tif err != nil {")
	g.L("\t\t\terrs = append(errs, fmt.Errorf(\"%s %%v: %%w\", id, err))", id.Single)
	g.L("\t\t\tcontinue")
	g.L("\t\t}")
	g.L("\t\tif err := s.h.egress.Send(ctx, conn, cmd, req); err != nil {")
	g.L("\t\t\terrs = append(errs, fmt.Errorf(\"%s %%v: %%w\", id, err))", id.Single)
	g.L("\t\t}")
	g.L("\t}")
	g.L("\treturn errors.Join(errs...)")
	g.L("}")
	g.L("")

	emitDeviceList(g, id)
}

// emitParseID 生成「注册表键 → 身份值」的反向转换（Devices 用）。
func emitParseID(g *codegen.GoFile, id bindIdentity) {
	if !id.Numeric {
		g.L("// %sParse 把注册表键还原成身份值（与 %s 互逆）。", id.Single, id.KeyFn)
		g.L("func %sParse(key string) (%s, bool) { return key, true }", id.Single, id.GoType)
		return
	}
	g.Use("strconv")
	g.L("// %sParse 把注册表键还原成身份值（与 %s 互逆）。", id.Single, id.KeyFn)
	if id.Signed {
		g.L("func %sParse(key string) (%s, bool) {", id.Single, id.GoType)
		g.L("\tv, err := strconv.ParseInt(key, 10, 64)")
		g.L("\tif err != nil {")
		g.L("\t\treturn 0, false")
		g.L("\t}")
		g.L("\treturn %s(v), true", id.GoType)
	} else {
		g.L("func %sParse(key string) (%s, bool) {", id.Single, id.GoType)
		g.L("\tv, err := strconv.ParseUint(key, 10, 64)")
		g.L("\tif err != nil {")
		g.L("\t\treturn 0, false")
		g.L("\t}")
		g.L("\treturn %s(v), true", id.GoType)
	}
	g.L("}")
}

// emitDeviceList 生成按 bind 类型的设备清单与在线判断。
//
// 注册表内部按规范化的字符串键存储，这里还原成业务侧的类型，
// 这样「取清单 → Send」不需要中间转换。
func emitDeviceList(g *codegen.GoFile, id bindIdentity) {
	g.L("// OnlineClientIds 返回当前在线客户端的身份快照（有序，已转成 bind 类型）。")
	g.L("//")
	g.L("//\t_ = h.Session.SendNoReply(ctx, h.Session.OnlineClientIds(), pb.CmdNotify, &pb.Notify{})")
	g.L("func (s *Session) OnlineClientIds() []%s {", id.GoType)
	g.L("\tif devices == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\tkeys := devices()")
	g.L("\tout := make([]%s, 0, len(keys))", id.GoType)
	g.L("\tfor _, k := range keys {")
	g.L("\t\tif v, ok := %sParse(k); ok {", id.Single)
	g.L("\t\t\tout = append(out, v)")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\treturn out")
	g.L("}")
	g.L("")
	g.L("// IsClientOnline 报告某个客户端当前是否有活跃连接。")
	g.L("func (s *Session) IsClientOnline(%s %s) bool {", id.Single, id.GoType)
	g.L("\tif online == nil {")
	g.L("\t\treturn false")
	g.L("\t}")
	g.L("\treturn online(%s(%s))", id.KeyFn, id.Single)
	g.L("}")
}

// intervalTaskName 返回该应答要改的周期任务名。
//
// periodic 默认改自己；登录（once）用 interval_task 指向别的任务。
func intervalTaskName(r ir.Route) string {
	if r.IntervalTask != "" {
		return r.IntervalTask
	}
	return r.Name
}

// emitStringSend 是未声明 bind 的服务端的兜底发送 API（字符串身份）。
func emitStringSend(g *codegen.GoFile) {
	g.L("// Send 向指定设备发请求并等待应答；clientID 为空表示本次请求的来源设备。")
	g.L("func (s *Session) Send(ctx context.Context, clientID string, cmd uint32, req, resp proto.Message) error {")
	g.L("\tconn, err := s.target(ctx, clientID)")
	g.L("\tif err != nil {")
	g.L("\t\treturn err")
	g.L("\t}")
	g.L("\treturn s.h.egress.Call(ctx, conn, cmd, req, resp)")
	g.L("}")
	g.L("")
	g.L("// SendNoReply 向指定设备发单向消息。")
	g.L("func (s *Session) SendNoReply(ctx context.Context, clientID string, cmd uint32, req proto.Message) error {")
	g.L("\tconn, err := s.target(ctx, clientID)")
	g.L("\tif err != nil {")
	g.L("\t\treturn err")
	g.L("\t}")
	g.L("\treturn s.h.egress.Send(ctx, conn, cmd, req)")
	g.L("}")
	g.L("")
	g.L("// OnlineClientIds 返回当前在线客户端的身份快照（有序）。")
	g.L("func (s *Session) OnlineClientIds() []string {")
	g.L("\tif devices == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\treturn devices()")
	g.L("}")
	g.L("")
	g.L("// IsClientOnline 报告某个客户端当前是否有活跃连接。")
	g.L("func (s *Session) IsClientOnline(clientID string) bool {")
	g.L("\tif online == nil {")
	g.L("\t\treturn false")
	g.L("\t}")
	g.L("\treturn online(clientID)")
	g.L("}")
}

// loginCheck 描述「登录应答里怎么判断失败」。
type loginCheck struct {
	Route       ir.Route
	OKField     string // 应答里的 bool 字段（如 ok）
	ReasonField string // 应答里的原因字段（如 reason），可空
}

// loginRejectField 找出客户端登录应答里的失败标记。
//
// 只在「客户端 + 声明 bind + 应答含 bool 字段」时返回；
// 没有 bool 字段的协议（如只回状态码）无法通用判断，交给业务。
func loginRejectField(desc *codec.ProtoDesc, svc ir.Service) *loginCheck {
	if desc == nil || svc.Role != ir.RoleClient {
		return nil
	}
	r, ok := svc.BindRoute()
	if !ok {
		return nil
	}
	if r.Kind != ir.KindOnce && r.Kind != ir.KindHandle {
		return nil
	}
	m, ok := desc.Messages[r.Resp]
	if !ok {
		return nil
	}
	f, ok := boolField(m)
	if !ok {
		return nil
	}
	reason, _ := stringField(m, "reason", "msg", "message", "error", "err")
	return &loginCheck{Route: r, OKField: f, ReasonField: reason}
}
