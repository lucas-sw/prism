package emitter

// 本文件生成出站会话与 handler 的会话代码。

import (
	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

func emitSession(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) ([]byte, error) {
	for _, r := range intervalRoutes(svc) {
		if err := checkIntervalField(desc, r); err != nil {
			return nil, err
		}
	}
	g := goFile("handler")
	g.Use("context")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	g.Use("google.golang.org/protobuf/proto")
	loginCheck := loginRejectField(desc, svc)

	g.L("// Session 是本服务的出站会话：Send 发请求并等应答，SendNoReply 发单向消息。")
	g.L("//")
	g.L("// 目标连接解析顺序：显式 clientID → ctx 里的本次请求来源 → 本端连接。")
	g.L("type Session struct {")
	g.L("\th *Handler")
	g.L("}")
	g.L("")
	g.L("// target 解析目标连接。")
	g.L("func (s *Session) target(ctx context.Context, clientID string) (%s.Conn, error) {", inter)
	if svc.Role == ir.RoleServer {
		g.L("\tif clientID != \"\" {")
		g.L("\t\tif conn := s.h.clients(clientID); conn != nil {")
		g.L("\t\t\treturn conn, nil")
		g.L("\t\t}")
		g.L("\t\treturn nil, %s.ErrOffline", inter)
		g.L("\t}")
	} else {
		g.L("\t_ = clientID // 客户端只有一条连接，不按身份寻址")
	}
	g.L("\tif c := %s.From(ctx); c != nil {", inter)
	g.L("\t\treturn c, nil")
	g.L("\t}")
	g.L("\tif conn := s.h.conn(); conn != nil {")
	g.L("\t\treturn conn, nil")
	g.L("\t}")
	g.L("\treturn nil, %s.ErrOffline", inter)
	g.L("}")
	g.L("")

	if svc.Role == ir.RoleServer {
		// 声明了 bind 就按该字段的类型生成定向发送（[]int32 / []string …）；
		// 没声明才退回统一的字符串身份。
		if id, ok := identityOf(desc, svc); ok {
			emitTargetedSend(g, inter, id)
		} else {
			emitStringSend(g)
		}
		g.L("")
		g.L("var (")
		g.L("\tdevices func() []string")
		g.L("\tonline  func(string) bool")
		g.L(")")
		g.L("")
		g.L("// SetDirectory 由 app/boot 注入设备清单与在线判断；业务不要调用。")
		g.L("//")
		g.L("// 放在包级变量而不是 Handler 字段上：handler.go 归业务所有，")
		g.L("// 生成器不能往里加字段，否则老工程升级后编译不过。")
		g.L("func SetDirectory(list func() []string, isOnline func(string) bool) {")
		g.L("\tdevices = list")
		g.L("\tonline = isOnline")
		g.L("}")
	} else {
		g.L("// Send 发请求并等待应答。")
		g.L("func (s *Session) Send(ctx context.Context, cmd uint32, req, resp proto.Message) error {")
		g.L("\tconn, err := s.target(ctx, \"\")")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\tif err := s.h.egress.Call(ctx, conn, cmd, req, resp); err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		if loginCheck != nil {
			g.L("\tif err := loginRejected(cmd, resp); err != nil {")
			g.L("\t\treturn err")
			g.L("\t}")
		}
		if len(intervalRoutes(svc)) > 0 {
			g.L("\ts.h.applyInterval(cmd, resp)")
		}
		g.L("\treturn nil")
		g.L("}")
		g.L("")
		g.L("// SendNoReply 发单向消息。")
		g.L("func (s *Session) SendNoReply(ctx context.Context, cmd uint32, req proto.Message) error {")
		g.L("\tconn, err := s.target(ctx, \"\")")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\treturn s.h.egress.Send(ctx, conn, cmd, req)")
		g.L("}")
	}

	if lc := loginCheck; lc != nil {
		pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("fmt")
		g.L("// loginRejected 把登录应答里的失败标记变成错误。")
		g.L("//")
		g.L("// 契约里 bind 的应答声明了 bool 字段（如 ok），登录被拒时必须让")
		g.L("// runOnce 失败，否则设备会当作已登录继续跑周期任务。")
		g.L("func loginRejected(cmd uint32, resp proto.Message) error {")
		g.L("\tif cmd != %s.Cmd%s {", pb, ir.GoIdent(lc.Route.Name))
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\tm, ok := resp.(*%s.%s)", pb, ir.GoIdent(lc.Route.Resp))
		g.L("\tif !ok {")
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\tif !m.Get%s() {", ir.GoIdent(lc.OKField))
		if lc.ReasonField != "" {
			g.L("\t\treturn fmt.Errorf(\"登录被拒: %%s\", m.Get%s())", ir.GoIdent(lc.ReasonField))
		} else {
			g.L("\t\treturn fmt.Errorf(\"登录被拒（对端返回失败）\")")
		}
		g.L("\t}")
		g.L("\treturn nil")
		g.L("}")
		g.L("")
	}

	// 取「本次请求的来源客户端」：数字 bind 用 GetClientId，字符串用 GetClientStr。
	// 取不到时打印告警并返回零值，业务不用再判 ok。
	{
		g.Use("log/slog")
		if id, ok := identityOf(desc, svc); ok && id.GoType != "string" {
			g.L("// GetClientId 返回本次请求来源客户端的身份（%s）。", id.GoType)
			g.L("//")
			g.L("// 取不到时打印告警并返回 0；客户端侧回落到本端连接。")
			g.L("func (h *Handler) GetClientId(ctx context.Context) %s {", id.GoType)
			g.L("\tvar key string")
			g.L("\tif c := %s.From(ctx); c != nil {", inter)
			g.L("\t\tkey = c.ClientID()")
			g.L("\t} else if h.conn != nil {")
			g.L("\t\tif conn := h.conn(); conn != nil {")
			g.L("\t\t\tkey = conn.ClientID()")
			g.L("\t\t}")
			g.L("\t}")
			g.L("\tif key == \"\" {")
			g.L("\t\tslog.Default().Warn(\"GetClientId: 没有来源连接\")")
			g.L("\t\treturn 0")
			g.L("\t}")
			g.L("\tv, ok := %sParse(key)", id.Single)
			g.L("\tif !ok {")
			g.L("\t\tslog.Default().Warn(\"GetClientId: 身份无法解析\", \"key\", key)")
			g.L("\t\treturn 0")
			g.L("\t}")
			g.L("\treturn v")
			g.L("}")
			g.L("")
		} else {
			g.L("// GetClientStr 返回本次请求来源客户端的身份（字符串）。")
			g.L("//")
			g.L("// 取不到时打印告警并返回空串；客户端侧回落到本端连接。")
			g.L("func (h *Handler) GetClientStr(ctx context.Context) string {")
			g.L("\tif c := %s.From(ctx); c != nil {", inter)
			g.L("\t\treturn c.ClientID()")
			g.L("\t}")
			g.L("\tif h.conn != nil {")
			g.L("\t\tif conn := h.conn(); conn != nil {")
			g.L("\t\t\treturn conn.ClientID()")
			g.L("\t\t}")
			g.L("\t}")
			g.L("\tslog.Default().Warn(\"GetClientStr: 没有来源连接\")")
			g.L("\treturn \"\"")
			g.L("}")
			g.L("")
		}
	}

	// 密钥协商等场景需要更新本连接的线格式状态：这里给出统一入口。
	{
		wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
		g.L("// WireCodec 返回本端连接的线格式实例（密钥协商后更新状态用）。")
		g.L("//")
		g.L("// 入站请求里优先取本次请求的来源连接；一次性任务等没有来源连接时")
		g.L("// 回落到本端连接。返回 nil 表示当前没有可用连接。")
		g.L("func (s *Session) WireCodec(ctx context.Context) %s.Codec {", wirePkg)
		g.L("\tif c := %s.From(ctx); c != nil {", inter)
		g.L("\t\tif pc, ok := c.(interface{ Codec() %s.Codec }); ok {", wirePkg)
		g.L("\t\t\treturn pc.Codec()")
		g.L("\t\t}")
		g.L("\t}")
		g.L("\tif conn := s.h.conn(); conn != nil {")
		g.L("\t\tif pc, ok := conn.(interface{ Codec() %s.Codec }); ok {", wirePkg)
		g.L("\t\t\treturn pc.Codec()")
		g.L("\t\t}")
		g.L("\t}")
		g.L("\treturn nil")
		g.L("}")
		g.L("")
	}

	if routes := intervalRoutes(svc); len(routes) > 0 {
		pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("time")
		g.L("")
		g.L("// applyInterval 把应答里的周期字段写回调度器（契约 interval_from）。")
		g.L("//")
		g.L("// 两个来源：periodic 用自己的应答改自己的周期；")
		g.L("// once（登录）用登录应答给 interval_task 指定的周期任务下发周期。")
		g.L("func (h *Handler) applyInterval(cmd uint32, resp proto.Message) {")
		g.L("\tif h.setTimer == nil {")
		g.L("\t\treturn")
		g.L("\t}")
		g.L("\tswitch cmd {")
		for _, r := range routes {
			g.L("\tcase %s.Cmd%s:", pb, ir.GoIdent(r.Name))
			g.L("\t\tm, ok := resp.(*%s.%s)", pb, ir.GoIdent(r.Resp))
			g.L("\t\tif !ok {")
			g.L("\t\t\treturn")
			g.L("\t\t}")
			g.L("\t\tif d := time.Duration(m.Get%s()) * time.Second; d > 0 {", ir.GoIdent(r.IntervalFrom))
			g.L("\t\t\t_ = h.SetTimer(%s, d)", quote(intervalTaskName(r)))
			g.L("\t\t}")
		}
		g.L("\t}")
		g.L("}")
	}
	return g.Bytes()
}

// emitHandlerPkg 生成 services/<svc>/handler。
//
// 规则：
//   - 一个函数一个文件：每条生成方法一个文件；
//   - handler.go 归业务（结构体 + 构造器），首次生成后不再覆盖；
//   - z_handler.go / z_tasks.go 是纯生成胶水，每次覆盖；
//   - z_session.go 每次覆盖；z_timer.go 首次生成（默认周期），之后归业务。
