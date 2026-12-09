package emitter

import (
	"fmt"
	"strings"
	"time"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件生成服务的业务骨架：
//
//	services/<svc>/
//	├── api.go                    package <svc>    对外契约（public 路由生成）
//	├── reqctx/reqctx.go          package reqctx   请求上下文：报文 + Session + Cache + DB
//	├── store/store.go            package store    服务独占的 cache / db
//	└── handler/                  package handler  业务层
//	    ├── handler.go            结构体 + New（手写，可加字段）
//	    ├── z_handler.go          入站分发表 + Deps（每次覆盖）
//	    ├── z_tasks.go            任务声明：Once / Tasks（每次覆盖）
//	    ├── timer.go              默认周期（首次生成，业务可改）
//	    ├── <group>/<msg>.go      业务方法（一报文一文件，group 建子包）
//	    └── <task>.go             本地周期任务（一任务一文件）
//
// 依赖方向：store → reqctx；handler → reqctx；api → handler。没有环。

// emitStorePkg 生成 services/<svc>/store/store.go。
func (e SkeletonEmitter) emitStorePkg(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("store")
	cachePkg := g.Use("github.com/lucas-sw/prism/pkg/cache")

	var copt []string
	if svc.Cache.Shards > 0 {
		copt = append(copt, fmt.Sprintf("%s.WithShards(%d)", cachePkg, svc.Cache.Shards))
	}
	if svc.Cache.TTL > 0 {
		copt = append(copt, fmt.Sprintf("%s.WithTTL(%d)", cachePkg, int64(svc.Cache.TTL)))
	}
	if svc.Cache.MaxEntries > 0 {
		copt = append(copt, fmt.Sprintf("%s.WithMaxEntries(%d)", cachePkg, svc.Cache.MaxEntries))
	}

	g.L("// Package store 是服务 %s 独占的数据访问层：每个服务一份实例，互不共享。", svc.Name)
	g.L("//")
	g.L("// 参数来自契约的 [cache] / [db]，改契约重新 gen 即可。")
	g.L("")
	g.L("// Store 封装本服务的缓存与数据库。")
	g.L("type Store struct {")
	g.L("\tCache *%s.Store // nil 表示契约未启用 [cache]", cachePkg)
	if svc.DB.Enabled {
		dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
		g.L("\tDB    *%s.DB", dbPkg)
	}
	g.L("}")
	g.L("")
	g.L("// New 构造本服务的数据访问层。")
	g.L("func New() *Store {")
	if svc.Cache.Enabled {
		g.L("\treturn &Store{Cache: %s.New(%s)}", cachePkg, strings.Join(copt, ", "))
	} else {
		g.L("\treturn &Store{}")
	}
	g.L("}")

	if svc.DB.Enabled {
		dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
		g.Use("context")
		g.Use("fmt")
		g.Use("os")
		g.Use("path/filepath")

		var dopt []string
		if svc.DB.LogSQL {
			dopt = append(dopt, dbPkg+".WithLogSQL(true)")
		}
		if svc.DB.SlowThreshold > 0 {
			dopt = append(dopt, fmt.Sprintf("%s.WithSlowThreshold(%d)", dbPkg, int64(svc.DB.SlowThreshold)))
		}
		if svc.DB.BusyTimeout > 0 {
			dopt = append(dopt, fmt.Sprintf("%s.WithBusyTimeout(%d)", dbPkg, int64(svc.DB.BusyTimeout)))
		}
		if svc.DB.MaxReadConns > 0 {
			dopt = append(dopt, fmt.Sprintf("%s.WithMaxReadConns(%d)", dbPkg, svc.DB.MaxReadConns))
		}

		g.L("")
		g.L("// Open 打开本服务独占的数据库（契约 [db].enabled = true 时生成）。")
		g.L("func (s *Store) Open(ctx context.Context) error {")
		g.L("\tif s.DB != nil {")
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\t_ = ctx")
		g.L("\tif dir := filepath.Dir(%s); dir != \".\" {", quote(svc.DB.DSN))
		g.L("\t\tif err := os.MkdirAll(dir, 0o755); err != nil {")
		g.L("\t\t\treturn fmt.Errorf(%s, err)", quote("create db dir: %w"))
		g.L("\t\t}")
		g.L("\t}")
		g.L("\td, err := %s.Open(%s%s)", dbPkg, quote(svc.DB.DSN), prefixComma(dopt))
		g.L("\tif err != nil {")
		g.L("\t\treturn fmt.Errorf(%s, err)", quote("open db: %w"))
		g.L("\t}")
		g.L("\ts.DB = d")
		g.L("\treturn nil")
		g.L("}")
		g.L("")
		g.L("// Close 关闭数据库。")
		g.L("func (s *Store) Close() error {")
		g.L("\tif s.DB == nil {")
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\treturn s.DB.Close()")
		g.L("}")
	}

	g.L("")
	g.L("// Save 写入一个键（示例）。")
	g.L("func (s *Store) Save(key, value string) {")
	g.L("\tif s.Cache == nil {")
	g.L("\t\treturn")
	g.L("\t}")
	g.L("\ts.Cache.SetString(key, value)")
	g.L("}")
	g.L("")
	g.L("// Load 读取一个键（示例）。")
	g.L("func (s *Store) Load(key string) (string, bool) {")
	g.L("\tif s.Cache == nil {")
	g.L("\t\treturn \"\", false")
	g.L("\t}")
	g.L("\treturn s.Cache.GetString(key)")
	g.L("}")
	return g.Bytes()
}

// emitReqCtx 生成 services/<svc>/reqctx/reqctx.go。
//
// 这是业务唯一的资源入口：Session / Cache / DB 全部从这里拿，
// 构造期不再向 handler 注入任何业务字段。
func emitReqCtx(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) ([]byte, error) {
	for _, r := range intervalRoutes(svc) {
		if err := checkIntervalField(desc, r); err != nil {
			return nil, err
		}
	}
	g := goFile("reqctx")
	g.Use("context")
	g.Use("time")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	cachePkg := g.Use("github.com/lucas-sw/prism/pkg/cache")
	dbPkg := ""
	if svc.DB.Enabled {
		dbPkg = g.Use("github.com/lucas-sw/prism/pkg/db")
	}
	g.Use("google.golang.org/protobuf/proto")

	g.L("// Package reqctx 是一次请求的上下文：业务只从它拿资源。")
	g.L("//")
	g.L("// 报文、连接、缓存、数据库、出站会话全部在这里，")
	g.L("// handler 结构体不持有任何业务依赖。")
	g.L("")

	g.L("// Deps 是装配期准备好、每请求共享的资源包。")
	g.L("type Deps struct {")
	g.L("\t// Egress 负责编码、超时、重试与观测。")
	g.L("\tEgress *%s.Egress", inter)
	g.L("\t// Conn 返回本端连接（客户端用；断线重连后仍然有效）。")
	g.L("\tConn func() %s.Conn", inter)
	if svc.Role == ir.RoleServer {
		g.L("\t// Clients 按身份找连接（服务端用）。")
		g.L("\tClients func(clientID string) %s.Conn", inter)
	}
	g.L("\t// Cache 是本服务的缓存实例；契约未启用 [cache] 时为 nil。")
	g.L("\tCache *%s.Store", cachePkg)
	if len(intervalRoutes(svc)) > 0 {
		g.L("\t// SetTimer 运行期覆盖周期任务的间隔（供 interval_from 使用）。")
		g.L("\tSetTimer func(task string, d time.Duration) error")
	}
	if svc.DB.Enabled {
		g.L("\t// DB 是本服务的数据层；契约未启用 [db] 时为 nil。")
		g.L("\tDB *%s.DB", dbPkg)
	}
	g.L("}")
	g.L("")

	g.L("// Session 是本次请求的对端会话。%s", sessionDoc(svc))
	g.L("type Session struct {")
	g.L("\tctx  context.Context")
	g.L("\tdeps Deps")
	g.L("\tconn %s.Conn // 本次请求的来源连接；周期任务里为 nil", inter)
	g.L("}")
	g.L("")
	g.L("// newSession 绑定本次请求的上下文与连接。")
	g.L("func newSession(ctx context.Context, d Deps, conn %s.Conn) *Session {", inter)
	g.L("\tif ctx == nil {")
	g.L("\t\tctx = context.Background()")
	g.L("\t}")
	g.L("\treturn &Session{ctx: ctx, deps: d, conn: conn}")
	g.L("}")
	g.L("")
	g.L("// target 解析目标连接：显式 clientID 优先，其次本次请求来源，最后本端连接。")
	g.L("func (s *Session) target(clientID string) (%s.Conn, error) {", inter)
	if svc.Role == ir.RoleServer {
		g.L("\tif clientID != \"\" {")
		g.L("\t\tif s.deps.Clients == nil {")
		g.L("\t\t\treturn nil, %s.ErrOffline", inter)
		g.L("\t\t}")
		g.L("\t\tif c := s.deps.Clients(clientID); c != nil {")
		g.L("\t\t\treturn c, nil")
		g.L("\t\t}")
		g.L("\t\treturn nil, %s.ErrOffline", inter)
		g.L("\t}")
	} else {
		g.L("\t_ = clientID // 客户端只有一条连接")
	}
	g.L("\tif s.conn != nil {")
	g.L("\t\treturn s.conn, nil")
	g.L("\t}")
	g.L("\tif s.deps.Conn != nil {")
	g.L("\t\tif c := s.deps.Conn(); c != nil {")
	g.L("\t\t\treturn c, nil")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\treturn nil, %s.ErrOffline", inter)
	g.L("}")
	g.L("")

	if svc.Role == ir.RoleServer {
		g.L("// Send 向指定设备发请求并等待应答；clientID 为空表示本次请求的来源设备。")
		g.L("func (s *Session) Send(clientID string, cmd uint32, req, resp proto.Message) error {")
		g.L("\tconn, err := s.target(clientID)")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\treturn s.deps.Egress.Call(s.ctx, conn, cmd, req, resp)")
		g.L("}")
		g.L("")
		g.L("// SendNoReply 向指定设备发单向消息；clientID 为空表示本次请求的来源设备。")
		g.L("func (s *Session) SendNoReply(clientID string, cmd uint32, req proto.Message) error {")
		g.L("\tconn, err := s.target(clientID)")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\treturn s.deps.Egress.Send(s.ctx, conn, cmd, req)")
		g.L("}")
	} else {
		g.L("// Send 发请求并等待应答。")
		g.L("func (s *Session) Send(cmd uint32, req, resp proto.Message) error {")
		g.L("\tconn, err := s.target(\"\")")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\tif err := s.deps.Egress.Call(s.ctx, conn, cmd, req, resp); err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		if len(intervalRoutes(svc)) > 0 {
			g.L("\ts.applyInterval(cmd, resp)")
		}
		g.L("\treturn nil")
		g.L("}")
		g.L("")
		g.L("// SendNoReply 发单向消息。")
		g.L("func (s *Session) SendNoReply(cmd uint32, req proto.Message) error {")
		g.L("\tconn, err := s.target(\"\")")
		g.L("\tif err != nil {")
		g.L("\t\treturn err")
		g.L("\t}")
		g.L("\treturn s.deps.Egress.Send(s.ctx, conn, cmd, req)")
		g.L("}")
	}
	g.L("")

	if routes := intervalRoutes(svc); len(routes) > 0 {
		pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.L("// applyInterval 把应答里的周期字段写回调度器（契约 interval_from）。")
		g.L("func (s *Session) applyInterval(cmd uint32, resp proto.Message) {")
		g.L("\tif s.deps.SetTimer == nil {")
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
			g.L("\t\t\t_ = s.deps.SetTimer(%s, d)", quote(r.Name))
			g.L("\t\t}")
		}
		g.L("\t}")
		g.L("}")
		g.L("")
	}

	g.L("// ReqCtx 是业务方法的第一个参数，同时实现了 context.Context。")
	g.L("type ReqCtx struct {")
	g.L("\t*%s.Context", inter)
	g.L("\tSession *Session")
	g.L("\tCache   *%s.Store // nil 表示契约未启用 [cache]", cachePkg)
	if svc.DB.Enabled {
		g.L("\tDB      *%s.DB // nil 表示契约未启用 [db]", dbPkg)
	}
	g.L("}")
	g.L("")
	g.L("// Deadline 实现 context.Context。")
	g.L("func (c *ReqCtx) Deadline() (time.Time, bool) { return c.Context.Ctx().Deadline() }")
	g.L("")
	g.L("// Done 实现 context.Context：连接断开或进程退出时关闭。")
	g.L("func (c *ReqCtx) Done() <-chan struct{} { return c.Context.Ctx().Done() }")
	g.L("")
	g.L("// Err 实现 context.Context。")
	g.L("func (c *ReqCtx) Err() error { return c.Context.Ctx().Err() }")
	g.L("")
	g.L("// Value 实现 context.Context。")
	g.L("func (c *ReqCtx) Value(key any) any { return c.Context.Ctx().Value(key) }")
	g.L("")
	g.L("// New 构造一次入站请求的上下文。")
	g.L("func New(c *%s.Context, d Deps) *ReqCtx {", inter)
	g.L("\treturn &ReqCtx{")
	g.L("\t\tContext: c,")
	g.L("\t\tSession: newSession(c.Ctx(), d, c.Conn),")
	g.L("\t\tCache:   d.Cache,")
	if svc.DB.Enabled {
		g.L("\t\tDB:      d.DB,")
	}
	g.L("\t}")
	g.L("}")
	g.L("")
	g.L("// NewBackground 构造没有入站连接的上下文（跨服务调用 public 方法、周期任务用）。")
	g.L("func NewBackground(base context.Context, d Deps) *ReqCtx {")
	g.L("\treturn &ReqCtx{")
	g.L("\t\tContext: %s.NewContext(base, nil, \"\", 0, 0, nil),", inter)
	g.L("\t\tSession: newSession(base, d, nil),")
	g.L("\t\tCache:   d.Cache,")
	if svc.DB.Enabled {
		g.L("\t\tDB:      d.DB,")
	}
	g.L("\t}")
	g.L("}")

	if r, ok := svc.BindRoute(); ok {
		method := r.BindMethod
		if method == "" {
			method = "To" + ir.GoIdent(r.Bind)
		}
		g.L("")
		g.L("// %s 返回本次请求来源连接的设备身份（契约 bind = %q）。", method, r.Bind)
		g.L("func (c *ReqCtx) %s() string { return c.ClientID }", method)
	}
	return g.Bytes()
}

// sessionDoc 描述本服务 Session 的目标解析规则。
func sessionDoc(svc ir.Service) string {
	if svc.Role == ir.RoleServer {
		return "服务端按 clientID 定向，clientID 为空时回到本次请求的来源设备。"
	}
	return "客户端固定发往本端连接。"
}

// emitHandlerPkg 生成 services/<svc>/handler。
//
// 规则：
//   - 一个函数一个文件：每条生成方法一个文件；
//   - handler.go 归业务（结构体 + 构造器），首次生成后不再覆盖；
//   - z_handler.go / z_tasks.go 是纯生成胶水，每次覆盖；
//   - timer.go 首次生成（默认周期），之后归业务。
func (e SkeletonEmitter) emitHandlerPkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/handler"
	incoming := svc.IncomingRoutes()

	out := []Artifact{}

	// ① handler.go：结构体 + 构造器。业务可自由加字段。
	hf := goFile("handler")
	q := hf.Use(svc.Pkg(p.Module) + "/reqctx")
	hf.L("// Handler 承载本服务的全部业务方法（一个报文 / 一个任务一个文件）。")
	hf.L("//")
	hf.L("// 这个类型归业务所有：prism gen 只在文件缺失时生成，之后可以自由加字段。")
	hf.L("//")
	hf.L("// 不要在这里持有 cache / db / 连接：它们都从 reqctx.ReqCtx 上取。")
	hf.L("type Handler struct {")
	hf.L("\tdeps %s.Deps", q)
	hf.L("}")
	hf.L("")
	hf.L("// New 由 gen/boot 注入资源包；业务方法只从 ctx 取资源。")
	hf.L("func New(d %s.Deps) *Handler { return &Handler{deps: d} }", q)
	hs, err := hf.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/handler.go", Content: hs, Policy: CreateIfMissing})

	// ② z_handler.go：入站分发表 + Deps（每次覆盖）。
	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	rq := g.Use(svc.Pkg(p.Module) + "/reqctx")
	var pb string
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("google.golang.org/protobuf/proto")
	}

	g.L("// Deps 返回构造期的资源包，供 api.go 构造后台上下文。")
	g.L("func (h *Handler) Deps() %s.Deps { return h.deps }", rq)
	g.L("")
	g.L("// Handlers 是命令号分发表：类型校验与错误语义由 interaction.NewHandlers 统一处理。")
	g.L("func (h *Handler) Handlers() map[uint32]%s.Handler {", inter)
	if len(incoming) == 0 {
		g.L("\treturn map[uint32]%s.Handler{}", inter)
	} else {
		seen := map[string]bool{}
		for _, r := range incoming {
			d := r.Dir()
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			alias := g.Use(svc.Pkg(p.Module) + "/handler/" + d)
			g.L("\t%sSvc := %s.New()", alias, alias)
		}
		if len(seen) > 0 {
			g.L("")
		}
		g.L("\treturn %s.NewHandlers([]%s.HandlerSpec{", inter, inter)
		for _, r := range incoming {
			g.L("\t\t{")
			g.L("\t\t\tCmd: %s.Cmd%s,", pb, ir.GoIdent(r.Name))
			g.L("\t\t\tNew: func() proto.Message { return &%s.%s{} },", pb, ir.GoIdent(r.Req))
			g.L("\t\t\tHandle: func(c *%s.Context, m proto.Message) error {", inter)
			recv := "h"
			if r.Dir() != "" {
				recv = ir.Snake(r.Group) + "Svc"
			}
			if r.EffectiveKind(svc.Role) == ir.KindNotify {
				g.L("\t\t\t\treturn %s.%s(%s.New(c, h.deps), m.(*%s.%s))", recv, r.Name, rq, pb, ir.GoIdent(r.Req))
			} else {
				g.L("\t\t\t\tres, err := %s.%s(%s.New(c, h.deps), m.(*%s.%s))", recv, r.Name, rq, pb, ir.GoIdent(r.Req))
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

	// ④ timer.go：默认周期，首次生成后归业务。
	if needsTimer(svc) {
		tsrc, err := emitTimerFile(svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/timer.go", Content: tsrc, Policy: CreateIfMissing})
	}

	// ⑤ 业务方法：一个报文 / 一个任务一个文件。
	for _, r := range svc.Routes {
		if r.EffectiveKind(svc.Role) == ir.KindNone {
			continue
		}
		fg := goFile("handler")
		fg.Use(svc.Pkg(p.Module) + "/reqctx")
		if r.Incoming(svc.Role) {
			fg.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		}
		recv, typ := "h", "Handler"
		if r.Dir() != "" {
			recv, typ = "s", "Service"
		}
		fg.Raw(handlerMethods(recv, typ, r, r.EffectiveKind(svc.Role)))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		rel := r.FileName() + ".go"
		pkg := "handler"
		if d := r.Dir(); d != "" {
			rel = d + "/" + rel
			pkg = ir.Snake(r.Group)
		}
		fsrc = setPackage(fsrc, pkg)
		out = append(out, Artifact{Path: dir + "/" + rel, Content: fsrc, Policy: CreateIfMissing})
	}
	for _, t := range svc.Tasks {
		fg := goFile("handler")
		fg.Use(svc.Pkg(p.Module) + "/reqctx")
		fg.Raw(taskMethod(t))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + ir.Snake(t.Name) + ".go", Content: fsrc, Policy: CreateIfMissing})
	}

	// ⑥ 每个分组的类型文件：Service + New（子包内只生成一次）。
	groups := map[string]bool{}
	for _, r := range incoming {
		gd := r.Dir()
		if gd == "" || groups[gd] {
			continue
		}
		groups[gd] = true
		gg := goFile(ir.Snake(r.Group))
		gg.L("// Package %s 是 %s 的业务分组。", ir.Snake(r.Group), r.Group)
		gg.L("//")
		gg.L("// 每个报文一个文件，方法挂在本类型的 Service 上。")
		gg.L("type Service struct{}")
		gg.L("")
		gg.L("// New 构造分组服务。")
		gg.L("func New() *Service { return &Service{} }")
		gsrc, err := gg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + gd + "/" + gd + ".go", Content: gsrc, Policy: CreateIfMissing})
	}

	return out, nil
}

// emitTaskDecl 生成 z_tasks.go：任务名常量、Once、Tasks。
func emitTaskDecl(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")

	once := svc.OnceRoutes()
	periodic := svc.PeriodicRoutes()
	locals := svc.Tasks
	rq := ""
	if len(once)+len(periodic)+len(locals) > 0 {
		rq = g.Use(svc.Pkg(p.Module) + "/reqctx")
	}

	var names []string
	for _, r := range once {
		names = append(names, r.Name)
	}
	for _, r := range periodic {
		names = append(names, r.Name)
	}
	for _, t := range locals {
		names = append(names, t.Name)
	}

	if len(names) > 0 {
		g.L("// 任务名：与业务方法同名，供 Timer / SetTimer 使用。")
		g.L("const (")
		for _, n := range names {
			g.L("\tTask%s = %s", ir.GoIdent(n), quote(n))
		}
		g.L(")")
		g.L("")
	}

	g.L("// Once 返回连接建立后按声明顺序执行一次的任务。")
	g.L("//")
	g.L("// 登录属于这里：它先跑完，周期任务才开始计时。")
	g.L("func (h *Handler) Once() []func(ctx *%s.Context) error {", inter)
	if len(once) == 0 {
		g.L("\treturn nil")
	} else {
		g.L("\treturn []func(ctx *%s.Context) error{", inter)
		for _, r := range once {
			g.L("\t\tfunc(c *%s.Context) error {", inter)
			g.L("\t\t\treturn h.%s(%s.New(c, h.deps))", r.Name, rq)
			g.L("\t\t},")
		}
		g.L("\t}")
	}
	g.L("}")
	g.L("")
	g.L("// Tasks 返回全部周期任务（含 [[task]] 声明的本地任务）。")
	g.L("func (h *Handler) Tasks() []%s.Task {", inter)
	if len(periodic) == 0 && len(locals) == 0 {
		g.L("\treturn nil")
	} else {
		g.L("\treturn []%s.Task{", inter)
		for _, r := range periodic {
			g.L("\t\t%s.NewTask(Task%s, h.Timer(Task%s), func(c *%s.Context) error {", inter, ir.GoIdent(r.Name), ir.GoIdent(r.Name), inter)
			g.L("\t\t\treturn h.%s(%s.New(c, h.deps))", r.Name, rq)
			g.L("\t\t}),")
		}
		for _, t := range locals {
			g.L("\t\t%s.NewTask(Task%s, h.Timer(Task%s), func(c *%s.Context) error {", inter, ir.GoIdent(t.Name), ir.GoIdent(t.Name), inter)
			g.L("\t\t\treturn h.%s(%s.New(c, h.deps))", t.Name, rq)
			g.L("\t\t}),")
		}
		g.L("\t}")
	}
	g.L("}")
	return g.Bytes()
}

// needsTimer 报告是否需要生成 timer.go。
func needsTimer(svc ir.Service) bool {
	return len(svc.PeriodicRoutes()) > 0 || len(svc.Tasks) > 0
}

// emitTimerFile 生成 timer.go：每个周期任务的默认间隔。
func emitTimerFile(svc ir.Service) ([]byte, error) {
	g := goFile("handler")
	g.Use("time")
	g.L("// Timer 返回每个周期任务的默认间隔；0 表示不周期调度。")
	g.L("//")
	g.L("// 默认值来自契约的 interval，业务可在此改造；")
	g.L("// 运行期用 ctx.SetTimer(TaskX, d) 覆盖，d <= 0 恢复这里的值。")
	g.L("func (h *Handler) Timer(task string) time.Duration {")
	g.L("\tswitch task {")
	for _, r := range svc.PeriodicRoutes() {
		g.L("\tcase Task%s:", ir.GoIdent(r.Name))
		g.L("\t\treturn %s", durLit(r.Interval))
	}
	for _, t := range svc.Tasks {
		g.L("\tcase Task%s:", ir.GoIdent(t.Name))
		g.L("\t\treturn %s", durLit(t.Interval))
	}
	g.L("\t}")
	g.L("\treturn 0")
	g.L("}")
	return g.Bytes()
}

// checkIntervalField 校验 interval_from 指向的应答字段存在且为数值。
func checkIntervalField(desc *codec.ProtoDesc, r ir.Route) error {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[r.Resp]
	if !ok {
		return fmt.Errorf("[interval_from] %s: 应答消息 %q 不存在", r.Name, r.Resp)
	}
	f, ok := m.Field(r.IntervalFrom)
	if !ok {
		return fmt.Errorf("[interval_from] %s: %s 没有字段 %q -> Hint: 指向周期秒数所在的数值字段",
			r.Name, r.Resp, r.IntervalFrom)
	}
	switch f.Type {
	case "INT32", "SINT32", "SFIXED32", "UINT32", "FIXED32",
		"INT64", "SINT64", "SFIXED64", "UINT64", "FIXED64":
		return nil
	}
	return fmt.Errorf("[interval_from] %s: %s.%s 的类型是 %s，必须是整数（秒）",
		r.Name, r.Resp, r.IntervalFrom, strings.ToLower(f.Type))
}

// intervalRoutes 返回声明了 interval_from 的路由。
func intervalRoutes(svc ir.Service) []ir.Route {
	var out []ir.Route
	for _, r := range svc.Routes {
		if r.IntervalFrom != "" {
			out = append(out, r)
		}
	}
	return out
}

// durLit 把时长写成可读的 time.Duration 表达式。
func durLit(d time.Duration) string {
	for _, u := range []struct {
		unit time.Duration
		name string
	}{{time.Hour, "time.Hour"}, {time.Minute, "time.Minute"}, {time.Second, "time.Second"}, {time.Millisecond, "time.Millisecond"}} {
		if d >= u.unit && d%u.unit == 0 {
			return fmt.Sprintf("%d * %s", int64(d/u.unit), u.name)
		}
	}
	return fmt.Sprintf("time.Duration(%d)", int64(d))
}

// handlerMethods 生成一个业务方法的骨架。
func handlerMethods(recv, typ string, r ir.Route, kind ir.Kind) string {
	var b strings.Builder
	switch kind {
	case ir.KindHandle:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (%s *%s) %s(ctx *reqctx.ReqCtx, req *pb.%s) (*pb.%s, error) {\n",
			recv, typ, r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n")
		fmt.Fprintf(&b, "\treturn &pb.%s{}, nil\n}\n\n", ir.GoIdent(r.Resp))
	case ir.KindNotify:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：只收不回）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (%s *%s) %s(ctx *reqctx.ReqCtx, req *pb.%s) error {\n",
			recv, typ, r.Name, ir.GoIdent(r.Req))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n\treturn nil\n}\n\n")
	case ir.KindOnce, ir.KindPeriodic:
		when := "在连接建立后调用一次"
		if r.Kind == ir.KindPeriodic {
			when = "按 Timer 的周期调用"
		}
		fmt.Fprintf(&b, "// %s 由框架%s（骨架：构造报文并调用 ctx.Session.Send）。\n", r.Name, when)
		fmt.Fprintf(&b, "func (%s *%s) %s(ctx *reqctx.ReqCtx) error {\n", recv, typ, r.Name)
		fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	}
	return b.String()
}

// taskMethod 生成一个本地周期任务的骨架。
func taskMethod(t ir.LocalTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s 是本地周期任务（骨架：不绑报文，只吃上下文）。\n", t.Name)
	fmt.Fprintf(&b, "func (h *Handler) %s(ctx *reqctx.ReqCtx) error {\n", t.Name)
	fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	return b.String()
}

// setPackage 把生成文件的包名改成子包名。
func setPackage(src []byte, pkg string) []byte {
	return []byte(strings.Replace(string(src), "package handler", "package "+pkg, 1))
}

// emitAPI 生成 services/<svc>/api.go：对外契约。
func (e SkeletonEmitter) emitAPI(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	handlerPkg := g.Use(svc.Pkg(p.Module) + "/handler")
	public := svc.PublicRoutes()
	var pb, q string
	if len(public) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		q = g.Use(svc.Pkg(p.Module) + "/reqctx")
		g.Use("context")
		for _, r := range public {
			if d := r.Dir(); d != "" {
				g.Use(svc.Pkg(p.Module) + "/handler/" + d)
			}
		}
	}

	g.L("// API 是服务 %s 对外暴露的能力（其他服务经 p.%s 调用）。", svc.Name, ir.GoIdent(svc.Name))
	g.L("//")
	g.L("// 由契约 public = true 的路由自动生成：每个 public 路由对应一个方法，")
	g.L("// 直接委托给 handler 的同名业务方法。")
	g.L("type API struct {")
	g.L("\th *%s.Handler", handlerPkg)
	g.L("}")
	g.L("")
	g.L("// NewAPI 构造对外门面。")
	g.L("func NewAPI(h *%s.Handler) *API { return &API{h: h} }", handlerPkg)

	for _, r := range public {
		recv := "a.h"
		if d := r.Dir(); d != "" {
			recv = ir.Snake(r.Group) + ".New()"
		}
		g.L("")
		g.L("// %s 由 public 路由生成：无入站连接，身份为空。", r.Name)
		if r.Unary() {
			g.L("func (a *API) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, ir.GoIdent(r.Req))
			g.L("\treturn %s.%s(%s.NewBackground(ctx, a.h.Deps()), req)", recv, r.Name, q)
			g.L("}")
			continue
		}
		g.L("func (a *API) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {",
			r.Name, pb, ir.GoIdent(r.Req), pb, ir.GoIdent(r.Resp))
		g.L("\treturn %s.%s(%s.NewBackground(ctx, a.h.Deps()), req)", recv, r.Name, q)
		g.L("}")
	}
	return g.Bytes()
}
