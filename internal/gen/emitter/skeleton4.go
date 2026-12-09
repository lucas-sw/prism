package emitter

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件生成服务的业务骨架：
//
//	services/<svc>/
//	├── api.go                    package <svc>    对外契约（public 路由生成）
//	├── z_session.go              出站会话：Send / SendNoReply
//	├── store/store.go            package store    服务独占的 cache / db
//	└── handler/                  package handler  业务层
//	    ├── handler.go            结构体 + New（手写，可加字段）
//	    ├── z_handler.go          入站分发表 + Deps（每次覆盖）
//	    ├── z_tasks.go            任务声明：Once / Tasks（每次覆盖）
//	    ├── z_session.go          出站会话 Session（每次覆盖）
//	    ├── z_timer.go            默认周期（首次生成，业务可改）
//	    ├── <msg>.go              业务方法（一报文一文件，全部平铺）
//	    └── <task>.go             本地周期任务（一任务一文件）
//
// 依赖方向：store ← handler ← api。没有环。
//
// 业务方法的第一个参数是标准 context.Context；缓存、数据库、会话都在 handler 上。

// emitStorePkg 生成 services/<svc>/store/store.go。
//
// 单例：装配层调一次 Init，业务随处 store.Store() 即可；
// 未 Init 就取用属于编程错误，直接 panic（fail fast）。
func (e SkeletonEmitter) emitStorePkg(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("store")
	g.Use("fmt")
	g.Use("sync")
	needDB := svc.DB.Enabled || len(p.SQL[svc.Name]) > 0
	if needDB {
		g.Use("context")
	}
	cachePkg := g.Use("github.com/lucas-sw/prism/pkg/cache")
	dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
	modelPkg := ""
	if len(p.SQL[svc.Name]) > 0 {
		modelPkg = g.Use(svc.Pkg(p.Module) + "/model/migrations")
	}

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

	g.L("// Package store 是服务 %s 独占的数据访问层：进程内单例。", svc.Name)
	g.L("//")
	g.L("// 装配层在 Setup 里调一次 Init，之后任何位置 store.Store() 取用：")
	g.L("//")
	g.L("//\tstore.Store().Cache().SetString(\"k\", \"v\")")
	g.L("//\tstore.Store().DB()")
	g.L("type Handle struct {")
	g.L("\tcache *%s.Store // nil 表示契约未启用 [cache]", cachePkg)
	g.L("\t\tdb    *%s.DB", dbPkg)
	g.L("}")
	g.L("")
	g.L("var (")
	g.L("\tmu      sync.RWMutex")
	g.L("\tcurrent *Handle")
	g.L(")")
	g.L("")
	g.L("// Config 是 Init 的参数，由 gen/boot 按契约装配。")
	g.L("type Config struct {")
	g.L("\t// DSN 是 SQLite 文件路径，如 data/%s.db。", svc.Name)
	g.L("\tDSN string")
	g.L("\t// Cache 非 nil 时初始化缓存。")
	g.L("\tCache *%s.Store", cachePkg)
	if modelPkg != "" {
		g.L("\t// Migrate 为真时启动即执行 model.Migrations() 建表。")
		g.L("\tMigrate bool")
	}
	g.L("}")
	g.L("")
	g.L("// Init 初始化单例；重复调用返回错误。")
	g.L("func Init(cfg Config) error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif current != nil {")
	g.L("\t\treturn fmt.Errorf(\"prism/store: %s: already initialized\")", svc.Name)
	g.L("\t}")
	g.L("\tst := &Handle{cache: cfg.Cache}")
	g.L("\tif cfg.DSN != \"\" {")
	g.L("\t\td, err := %s.Open(cfg.DSN)", dbPkg)
	g.L("\t\tif err != nil {")
	g.L("\t\t\treturn fmt.Errorf(\"prism/store: %s: open db: %%w\", err)", svc.Name)
	g.L("\t\t}")
	if modelPkg != "" {
		g.L("\t\tif cfg.Migrate {")
		g.L("\t\t\tif err := d.Migrate(context.Background(), %s.Migrations()); err != nil {", modelPkg)
		g.L("\t\t\t\t_ = d.Close()")
		g.L("\t\t\t\treturn fmt.Errorf(\"prism/store: %s: migrate: %%w\", err)", svc.Name)
		g.L("\t\t\t}")
		g.L("\t\t}")
	}
	g.L("\t\tst.db = d")
	g.L("\t}")
	g.L("\tcurrent = st")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
	g.L("// Store 返回单例。Init 之前调用会 panic：装配层必须保证先 Init。")
	g.L("func Store() *Handle {")
	g.L("\tmu.RLock()")
	g.L("\tst := current")
	g.L("\tmu.RUnlock()")
	g.L("\tif st == nil {")
	g.L("\t\tpanic(\"prism/store: %s: Store() called before Init\")", svc.Name)
	g.L("\t}")
	g.L("\treturn st")
	g.L("}")
	g.L("")
	g.L("// Cache 返回缓存实例；契约未启用 [cache] 时返回 nil。")
	g.L("func (s *Handle) Cache() *%s.Store { return s.cache }", cachePkg)
	g.L("")
	g.L("// DB 返回数据库连接；未配置 DSN 时返回 nil。")
	if needDB {
		g.L("func (s *Handle) DB() *%s.DB { return s.db }", dbPkg)
	} else {
		g.L("func (s *Handle) DB() *%s.DB { return nil }", dbPkg)
	}
	g.L("")
	g.L("// Close 关闭数据库并清空单例（幂等）。")
	g.L("func Close() error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif current == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\terr := current.close()")
	g.L("\tcurrent = nil")
	g.L("\treturn err")
	g.L("}")
	g.L("")
	g.L("// close 释放底层连接。")
	g.L("func (s *Handle) close() error {")
	g.L("\tif s.db == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\treturn s.db.Close()")
	g.L("}")
	g.L("")
	g.L("// NewCache 按契约 [cache] 的参数构造缓存；未启用时返回 nil。")
	g.L("func NewCache() *%s.Store {", cachePkg)
	if svc.Cache.Enabled {
		g.L("\treturn %s.New(%s)", cachePkg, strings.Join(copt, ", "))
	} else {
		g.L("\treturn nil")
	}
	g.L("}")
	return g.Bytes()
}

// emitSession 生成 services/<svc>/z_session.go：出站会话。
//
// Session 由 handler 持有，入站请求与周期任务共用同一份实现：
// 发送时从 ctx 里取「本次请求的来源连接」，取不到就回落到本端连接。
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

	if routes := intervalRoutes(svc); len(routes) > 0 {
		pb := g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("time")
		g.L("")
		g.L("// applyInterval 把应答里的周期字段写回调度器（契约 interval_from）。")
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
			g.L("\t\t\t_ = h.SetTimer(%s, d)", quote(r.Name))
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
func (e SkeletonEmitter) emitHandlerPkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/handler"
	incoming := svc.IncomingRoutes()

	out := []Artifact{}

	// ① handler.go：结构体 + 构造器。资源全部挂在 Handler 上。
	hf := goFile("handler")
	hf.Use("context")
	hinter := hf.Use("github.com/lucas-sw/prism/pkg/interaction")
	if needsTimer(svc) {
		hf.Use("time")
	}
	hcache := hf.Use("github.com/lucas-sw/prism/pkg/cache")
	hdb := ""
	if svc.DB.Enabled {
		hdb = hf.Use("github.com/lucas-sw/prism/pkg/db")
	}
	hf.L("// Handler 承载本服务的全部业务方法与依赖（一个报文 / 一个任务一个文件）。")
	hf.L("//")
	hf.L("// 这个类型归业务所有：prism gen 只在文件缺失时生成，之后可以自由加字段。")
	hf.L("//")

	hf.L("type Handler struct {")
	hf.L("	Session *Session")
	hf.L("	Cache   *%s.Store // nil 表示契约未启用 [cache]", hcache)
	if svc.DB.Enabled {
		hf.L("	DB      *%s.DB // nil 表示契约未启用 [db]", hdb)
	}
	hf.L("")
	hf.L("	// 以下由 gen/boot 注入，业务不要直接改。")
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
	hf.L("// New 由 gen/boot 注入依赖；业务方法只从 h 与 ctx 取资源。")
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
		hf.L("// SetClients 由 gen/boot 注入：按身份找连接。")
		hf.L("func (h *Handler) SetClients(fn func(clientID string) %s.Conn) { h.clients = fn }", hinter)
	}
	if needsTimer(svc) {
		hf.L("")
		hf.L("// SetTimerSource 由 gen/boot 注入调度器；未接入时 SetTimer 返回 ErrNoScheduler。")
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
		fg := goFile("handler")
		fg.Use("context")
		if r.Incoming(svc.Role) || r.EffectiveKind(svc.Role) == ir.KindEmit {
			fg.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		}
		fg.Raw(handlerMethods(r, r.EffectiveKind(svc.Role)))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + r.FileName() + ".go", Content: fsrc, Policy: CreateIfMissing})
	}
	for _, t := range svc.Tasks {
		fg := goFile("handler")
		fg.Use("context")
		fg.Raw(taskMethod(t))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + ir.Snake(t.Name) + ".go", Content: fsrc, Policy: CreateIfMissing})
	}

	// ⑥ 自写信封 codec 模板：契约声明 [codec] file 时，先在 proto 目录旁边
	// 铺一份能跑的最小实现（首次生成，之后归业务）。
	if svc.Codec.Custom != "" {
		if tpl, ok := customCodecTemplate(p, svc, e.descFor(svc)); ok {
			out = append(out, Artifact{Path: tpl.Path, Content: tpl.Content, Policy: CreateIfMissing})
		}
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
			g.L("\t\t\treturn h.%s(c.Ctx())", r.Name)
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
			g.L("\t\t\treturn h.%s(c.Ctx())", r.Name)
			g.L("\t\t}),")
		}
		for _, t := range locals {
			g.L("\t\t%s.NewTask(Task%s, h.Timer(Task%s), func(c *%s.Context) error {", inter, ir.GoIdent(t.Name), ir.GoIdent(t.Name), inter)
			g.L("\t\t\treturn h.%s(c.Ctx())", t.Name)
			g.L("\t\t}),")
		}
		g.L("\t}")
	}
	g.L("}")
	return g.Bytes()
}

// needsTimer 报告是否需要生成 z_timer.go。
func needsTimer(svc ir.Service) bool {
	return len(svc.PeriodicRoutes()) > 0 || len(svc.Tasks) > 0
}

// emitTimerFile 生成 z_timer.go：每个周期任务的默认间隔。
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
func handlerMethods(r ir.Route, kind ir.Kind) string {
	var b strings.Builder
	switch kind {
	case ir.KindHandle:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n",
			r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n")
		fmt.Fprintf(&b, "\treturn &pb.%s{}, nil\n}\n\n", ir.GoIdent(r.Resp))
	case ir.KindNotify:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：只收不回）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) error {\n",
			r.Name, ir.GoIdent(r.Req))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n\treturn nil\n}\n\n")
	case ir.KindOnce, ir.KindPeriodic:
		when := "在连接建立后调用一次"
		if r.Kind == ir.KindPeriodic {
			when = "按 Timer 的周期调用"
		}
		fmt.Fprintf(&b, "// %s 由框架%s（骨架：构造报文并调用 h.Session.Send）。\n", r.Name, when)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context) error {\n", r.Name)
		fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	case ir.KindEmit:
		// 按需推送：框架不调度，只提供一个签名统一的发送入口。
		fmt.Fprintf(&b, "// %s 由业务按需推送（kind = emit，框架不会主动调用）。\n", r.Name)
		fmt.Fprintf(&b, "//\n")
		fmt.Fprintf(&b, "// 发送 %s 并等待 %s。\n", r.Req, r.Resp)
		if r.Resp == "" {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) error {\n",
				r.Name, ir.GoIdent(r.Req))
			fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, pb.Cmd%s, req)\n}\n\n", ir.GoIdent(r.Name))
		} else {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
			fmt.Fprintf(&b, "\tans := &pb.%s{}\n", ir.GoIdent(r.Resp))
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, pb.Cmd%s, req, ans); err != nil {\n", ir.GoIdent(r.Name))
			fmt.Fprintf(&b, "\t\treturn nil, err\n\t}\n\treturn ans, nil\n}\n\n")
		}
	}
	return b.String()
}

// taskMethod 生成一个本地周期任务的骨架。
func taskMethod(t ir.LocalTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s 是本地周期任务（骨架：不绑报文，只吃上下文）。\n", t.Name)
	fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context) error {\n", t.Name)
	fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	return b.String()
}

// emitAPI 生成 services/<svc>/api.go：对外契约。
func (e SkeletonEmitter) emitAPI(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	handlerPkg := g.Use(svc.Pkg(p.Module) + "/handler")
	public := svc.PublicRoutes()
	var pb string
	if len(public) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		g.Use("context")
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
		kind := r.EffectiveKind(svc.Role)
		recv := "a.h"
		g.L("")
		if kind == ir.KindEmit {
			g.L("// %s 由 public + emit 生成：把本服务的发送能力暴露给其他模块。", r.Name)
		} else {
			g.L("// %s 由 public 路由生成：无入站连接，身份为空。", r.Name)
		}
		// 入站单向（notify）：(ctx, req) error
		if kind == ir.KindNotify {
			g.L("func (a *API) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, ir.GoIdent(r.Req))
			g.L("\treturn %s.%s(ctx, req)", recv, r.Name)
			g.L("}")
			continue
		}
		// 其余（handle / emit）都返回 (ans, error)；emit 无 resp 时返回 error
		if kind == ir.KindEmit && r.Resp == "" {
			g.L("func (a *API) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, ir.GoIdent(r.Req))
			g.L("\treturn %s.%s(ctx, req)", recv, r.Name)
			g.L("}")
			continue
		}
		g.L("func (a *API) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {",
			r.Name, pb, ir.GoIdent(r.Req), pb, ir.GoIdent(r.Resp))
		g.L("\treturn %s.%s(ctx, req)", recv, r.Name)
		g.L("}")
	}
	return g.Bytes()
}

// customCodecTemplate 生成自写 codec 的起步实现（CreateIfMissing）。
//
// 这是把「信封里除 body 之外的字段」交给业务的唯一入口：
// command / sourceTerminalId / destinationTerminalId / requestId / sentAtMs
// 由业务在 Encode 里填、在 Decode 里读，生成器不再插手。
func customCodecTemplate(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) (Artifact, bool) {
	// Project.Root 是工程根；把绝对路径换成工程内的相对路径作为产物路径。
	rel, err := filepath.Rel(p.Root, svc.Codec.Custom)
	if err != nil || strings.HasPrefix(rel, "..") {
		return Artifact{}, false
	}
	pkg := protoStem(svc.Proto)
	path := filepath.ToSlash(rel)
	msg, _ := svc.Codec.Options["msg"].(string)
	if msg == "" {
		msg = "Packet"
	}
	g := goFile(pkg)
	pb := g.Use(ProtoPkgModule(p, svc.Proto))
	sess := g.Use("github.com/lucas-sw/prism/pkg/session")
	g.Use("google.golang.org/protobuf/proto")
	g.Use("errors")
	g.Use("fmt")
	g.Use("reflect")
	g.Use("time")

	g.L("// Package %s 是业务自写的信封编解码器。", pkg)
	g.L("//")
	g.L("// 契约写 [codec] file 后，生成器只负责转发到这里：")
	g.L("// command / 终端地址 / 时间戳这些业务字段都在本文件里填。")
	g.L("// prism gen 不会覆盖本文件。")
	g.L("")
	g.L("// EnvelopeCodec 返回本包实现。")
	g.L("func EnvelopeCodec() %s.EnvelopeCodec { return codec{} }", sess)
	g.L("")
	g.L("type codec struct{}")
	g.L("")
	g.L("// Decode 把整帧解成 envelope：从这里读出业务字段。")
	g.L("func (codec) Decode(frame []byte) (%s.Envelope, error) {", sess)
	g.L("\tpkt := &%s.%s{}", pb, ir.GoIdent(msg))
	g.L("\tif err := proto.Unmarshal(frame, pkt); err != nil {")
	g.L("\t\treturn %s.Envelope{}, err", sess)
	g.L("\t}")
	g.L("\tenv := %s.Envelope{", sess)
	g.L("\t\tCmd:    uint32(pkt.GetCommand()),")
	g.L("\t\tReqID:  uint32(pkt.GetSeq()),")
	g.L("\t\tRaw:    pkt,")
	g.L("\t\tBody:   %s.EnvelopeBody{},", sess)
	g.L("\t}")
	g.L("\tif m := bodyMessage(pkt); m != nil {")
	g.L("\t\tenv.Body.Msg = m")
	g.L("\t\tif raw, err := proto.Marshal(m); err == nil {")
	g.L("\t\t\tenv.Body.Raw = raw")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\tenv.IsResp = pkt.GetCommand() >= 0x80")
	g.L("\treturn env, nil")
	g.L("}")
	g.L("")
	g.L("// Encode 把 envelope 编回整帧：从这里填业务字段。")
	g.L("func (codec) Encode(env %s.Envelope) ([]byte, error) {", sess)
	g.L("\tpkt := &%s.%s{", pb, ir.GoIdent(msg))
	g.L("\t\tProtocolVersion: 1,")
	g.L("\t\tCommand:         %s.OpssCommand(env.Cmd),", pb)
	g.L("\t\tSeq:             uint64(env.ReqID),")
	g.L("\t\tSentAtMs:        time.Now().UnixMilli(),")
	g.L("\t}")
	g.L("\tif err := setBody(pkt, env); err != nil {")
	g.L("\t\treturn nil, err")
	g.L("\t}")
	g.L("\treturn proto.Marshal(pkt)")
	g.L("}")
	g.L("")
	g.L("// bodyMessage 返回信封里的业务消息；body 未设置时返回 nil。")
	g.L("func bodyMessage(pkt *%s.%s) proto.Message {", pb, ir.GoIdent(msg))
	g.L("\tswitch b := pkt.GetBody().(type) {")
	for _, b := range envelopeBranches(desc, msg) {
		g.L("\tcase *%s.%s_%s:", pb, ir.GoIdent(msg), ir.GoIdent(b.field))
		g.L("\t\treturn b.%s", ir.GoIdent(b.field))
	}
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
	g.L("// setBody 把 envelope 携带的业务消息写回 oneof。")
	g.L("func setBody(pkt *%s.%s, env %s.Envelope) error {", pb, ir.GoIdent(msg), sess)
	g.L("\tif env.Body.Msg == nil {")
	g.L("\t\tif len(env.Body.Raw) == 0 {")
	g.L("\t\t\treturn nil")
	g.L("\t\t}")
	g.L("\t\treturn errors.New(\"envelope: empty body\")")
	g.L("\t}")
	g.L("\tswitch m := env.Body.Msg.(type) {")
	for _, b := range envelopeBranches(desc, msg) {
		g.L("\tcase *%s.%s:", pb, ir.GoIdent(b.msg))
		g.L("\t\tpkt.Body = &%s.%s_%s{%s: m}", pb, ir.GoIdent(msg), ir.GoIdent(b.field), ir.GoIdent(b.field))
	}
	g.L("\tdefault:")
	g.L("\t\treturn errors.New(\"envelope: unsupported body \" + typeOf(m))")
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
	g.L("// typeOf 返回载荷类型名，用于错误信息。")
	g.L("func typeOf(v any) string {")
	g.L("\tif v == nil {")
	g.L("\t\treturn \"<nil>\"")
	g.L("\t}")
	g.L("\treturn fmt.Sprint(reflect.TypeOf(v))")
	g.L("}")
	g.L("")
	g.L("// BuildReply 以请求为模板构造应答：交换源/目的终端地址。")
	g.L("func (codec) BuildReply(req %s.Envelope, payload []byte) %s.Envelope {", sess, sess)
	g.L("\treply := req")
	g.L("\treply.IsResp = true")
	g.L("\treply.Body = %s.EnvelopeBody{Raw: payload}", sess)
	g.L("\treturn reply")
	g.L("}")

	src, err := g.Bytes()
	if err != nil {
		return Artifact{}, false
	}
	return Artifact{Path: path, Content: src, Policy: CreateIfMissing}, true
}

// branchField 是信封 oneof 的一个分支。
type branchField struct {
	msg   string
	field string
}

// envelopeBranches 按 oneof 声明顺序返回分支（消息名 + 字段名）。
func envelopeBranches(desc *codec.ProtoDesc, envelope string) []branchField {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[envelope]
	if !ok {
		return nil
	}
	var out []branchField
	for _, fields := range m.Oneofs {
		for _, name := range fields {
			f, ok := m.Field(name)
			if !ok || f.TypeName == "" {
				continue
			}
			out = append(out, branchField{msg: codec.TrimPkg(f.TypeName, desc.Package), field: f.Name})
		}
	}
	return out
}
