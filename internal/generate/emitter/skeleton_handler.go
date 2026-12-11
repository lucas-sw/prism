package emitter

// 本文件生成 handler 包与入站分发表。

import "github.com/lucas-sw/prism/internal/generate/ir"

func (e SkeletonEmitter) emitHandlerPkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/handler"
	incoming := svc.IncomingRoutes()
	// 服务端声明 bind 后，emit 的目标参数使用该字段的类型（如 int32），
	// 与 Session 的定向发送 API 保持一致。
	id, hasID := identityOf(e.descFor(svc), svc)

	out := []Artifact{}

	// ⓪ z_pb.go：accept / reject 应答构造（契约有 Reply 消息时覆盖生成）。
	if zpb, name, ok := emitReplyHelpers(p, svc, e.descFor(svc)); ok {
		out = append(out, Artifact{Path: dir + "/" + name, Content: zpb, Policy: Overwrite})
	}

	// ① handler.go：结构体 + 构造器。资源全部挂在 Handler 上。
	hf := goFileUser("handler")
	hf.Use("context")
	hinter := hf.Use("github.com/lucas-sw/prism/pkg/interaction")
	if needsTimer(svc) {
		hf.Use("time")
	}
	hf.L("// Handler 承载本服务的全部业务方法与依赖（一个报文 / 一个任务一个文件）。")
	hf.L("//")
	hf.L("// 这个类型归业务所有：prism generate 只在文件缺失时生成，之后可以自由加字段。")
	hf.L("//")

	hf.L("// 缓存与数据库不在这里：用 infra.Cache() / infra.DB() 取。")
	hf.L("type Handler struct {")
	hf.L("	Session *Session")
	hf.L("")
	hf.L("	// 以下由 app/boot 注入，业务不要直接改。")
	hf.L("	egress   *%s.Egress", hinter)
	hf.L("	conn     func() %s.Conn // 本端连接（客户端断线重连后自动指向新连接）", hinter)
	if svc.Role == ir.RoleServer {
		hf.L("	clients  func(clientID string) %s.Conn // 按身份找连接", hinter)
	}
	if needsTimer(svc) {
		hf.L("	setTimer func(task string, d time.Duration) error")
	}
	hf.L("}")
	hf.L("")
	hf.L("// New 由 app/boot 注入依赖；业务方法只从 h 与 ctx 取资源。")
	hf.L("func New(egress *%s.Egress, conn func() %s.Conn) *Handler {", hinter, hinter)
	hf.L("\th := &Handler{egress: egress, conn: conn}")
	hf.L("\th.Session = &Session{h: h}")
	hf.L("\treturn h")
	hf.L("}")
	if needsTimer(svc) {
		hf.L("")
		hf.L("// SetTimer 运行期调整某条周期任务的间隔；d <= 0 恢复 Timer 里的默认值。")
		hf.L("//")
		hf.L("// 任务名用生成的方法名（Login / Ping / ...）。未接入调度器时返回错误。")
		hf.L("func (h *Handler) SetTimer(task string, d time.Duration) error {")
		hf.L("	if h.setTimer == nil {")
		hf.L("		return %s.ErrNoScheduler", hinter)
		hf.L("	}")
		hf.L("	return h.setTimer(task, d)")
		hf.L("}")
	}
	if svc.Role == ir.RoleServer {
		hf.L("")
		hf.L("// SetClients 由 app/boot 注入：按身份找连接。")
		hf.L("func (h *Handler) SetClients(fn func(clientID string) %s.Conn) { h.clients = fn }", hinter)
	}
	if needsTimer(svc) {
		hf.L("")
		hf.L("// SetTimerSource 由 app/boot 注入调度器；未接入时 SetTimer 返回 ErrNoScheduler。")
		hf.L("func (h *Handler) SetTimerSource(fn func(task string, d time.Duration) error) { h.setTimer = fn }")
	}
	hf.L("")
	hf.L("// _ 保证 Handler 与 context 包的契约不被误删（业务方法参数用 ctx context.Context）。")
	hf.L("var _ = context.Background")
	hs, err := hf.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/handler.go", Content: hs, Policy: CreateIfMissing})

	// ② z_handler.go：入站分发表 + Deps（每次覆盖）。
	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	var pb string
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("google.golang.org/protobuf/proto")
	}

	g.L("// Handlers 是命令号分发表：类型校验与错误语义由 interaction.NewHandlers 统一处理。")
	g.L("func (h *Handler) Handlers() map[uint32]%s.Handler {", inter)
	if len(incoming) == 0 {
		g.L("\treturn map[uint32]%s.Handler{}", inter)
	} else {
		g.L("\treturn %s.NewHandlers([]%s.HandlerSpec{", inter, inter)
		for _, r := range incoming {
			g.L("\t\t{")
			g.L("\t\t\tCmd: %s.Cmd%s,", pb, ir.GoIdent(r.Name))
			g.L("\t\t\tNew: func() proto.Message { return &%s.%s{} },", pb, ir.GoIdent(r.Req))
			g.L("\t\t\tHandle: func(c *%s.Context, m proto.Message) error {", inter)
			recv := "h"
			g.L("\t\t\t\tctx := %s.WithConn(c.Ctx(), c.Conn)", inter)
			if r.EffectiveKind(svc.Role) == ir.KindNotify {
				g.L("\t\t\t\treturn %s.%s(ctx, m.(*%s.%s))", recv, r.Name, pb, ir.GoIdent(r.Req))
			} else {
				g.L("\t\t\t\tres, err := %s.%s(ctx, m.(*%s.%s))", recv, r.Name, pb, ir.GoIdent(r.Req))
				g.L("\t\t\t\tc.Resp = res")
				g.L("\t\t\t\treturn err")
			}
			g.L("\t\t\t},")
			g.L("\t\t},")
		}
		g.L("\t})")
	}
	g.L("}")
	src, err := g.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/z_handler.go", Content: src, Policy: Overwrite})

	// ③ z_tasks.go：任务声明（一次性 + 周期），每次覆盖。
	tasksFile, err := emitTaskDecl(p, svc)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/z_tasks.go", Content: tasksFile, Policy: Overwrite})

	// ④ z_timer.go：默认周期，首次生成后归业务。
	if needsTimer(svc) {
		tsrc, err := emitTimerFile(svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/z_timer.go", Content: tsrc, Policy: CreateIfMissing})
	}

	// ⑤ 业务方法：一个报文 / 一个任务一个文件。
	for _, r := range svc.Routes {
		if r.EffectiveKind(svc.Role) == ir.KindNone {
			continue
		}
		fg := goFileUser("handler")
		fg.Use("context")
		if r.Incoming(svc.Role) || r.EffectiveKind(svc.Role) == ir.KindEmit {
			fg.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		}
		fg.Raw(handlerMethods(r, r.EffectiveKind(svc.Role), svc.Role, id, hasID))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + r.FileName() + ".go", Content: fsrc, Policy: CreateIfMissing})
	}
	for _, t := range svc.Tasks {
		fg := goFileUser("handler")
		fg.Use("context")
		fg.Raw(taskMethod(t))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + ir.Snake(t.Name) + ".go", Content: fsrc, Policy: CreateIfMissing})
	}

	// ⑥ 自定义线格式骨架：契约声明 [codec] type = "custom" + file 时，
	// 在 proto 目录旁边铺一份能跑的最小实现（首次生成，之后归业务）。
	if svc.Codec.Custom != "" && svc.Codec.Type == "custom" {
		if tpl, ok := customFrameTemplate(p, svc); ok {
			out = append(out, Artifact{Path: tpl.Path, Content: tpl.Content, Policy: CreateIfMissing})
		}
	}

	return out, nil
}

// emitTaskDecl 生成 z_tasks.go：任务名常量、Once、Tasks。
