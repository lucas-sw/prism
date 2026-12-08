package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/codegen"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件生成服务的四层骨架：
//
//	services/<svc>/
//	├── api.go                    package <svc>    对外契约（public 路由生成，经 p.<Service> 调用）
//	├── reqctx/reqctx.go          package reqctx   请求上下文：interaction.Context + Store + To + 身份方法
//	├── store/store.go            package store    服务独占的 cache / db
//	└── handler/                  package handler  协议入站层
//	    ├── handler.go            结构体 + New + Outbound（手写）
//	    ├── z_handler.go          注册表 + 定向查找（每次覆盖）
//	    ├── on_*.go               生命周期钩子（一函数一文件）
//	    ├── <group>/<msg>.go      业务方法（一报文一文件，group 建子包）
//	    └── internal/             自起子服务
//
// 依赖方向：store ← handler ← internal；reqctx 依赖 store；api 依赖 handler。没有环。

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
	g.L("// Load 读取一个键。")
	g.L("func (s *Store) Load(key string) (string, bool) {")
	g.L("\tif s.Cache == nil {")
	g.L("\t\treturn \"\", false")
	g.L("\t}")
	g.L("\treturn s.Cache.GetString(key)")
	g.L("}")
	return g.Bytes()
}

// emitReqCtx 生成 services/<svc>/reqctx/reqctx.go。
func emitReqCtx(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("reqctx")
	g.Use("context")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	st := g.Use(p.Module + "/services/" + svc.Name + "/store")

	g.L("// Package reqctx 是一次入站请求的上下文。")
	g.L("//")
	g.L("// 内嵌 interaction.Context（命令、连接、载荷），并携带本服务的 Store，")
	g.L("// 因此 handler 方法不必自己去找 cache / db。")
	g.L("")
	g.L("// To 按设备身份定位一条连接（服务端定向推送用）；未绑定时返回 ErrOffline。")
	g.L("type To func(clientID string) %s.Conn", inter)
	g.L("")
	g.L("// ReqCtx 是 handler 的第一个参数。")
	g.L("type ReqCtx struct {")
	g.L("\t*%s.Context", inter)
	g.L("\tStore *%s.Store", st)
	g.L("\tTo    To // 定向发送：ctx.To(\"dev-1\").Send(cmd, payload)")
	g.L("}")
	g.L("")
	g.L("// New 构造请求上下文。")
	g.L("func New(c *%s.Context, st *%s.Store, to To) *ReqCtx {", inter, st)
	g.L("\treturn &ReqCtx{Context: c, Store: st, To: to}")
	g.L("}")
	g.L("")
	g.L("// NewBackground 构造没有入站连接的上下文（跨服务调用 public 方法时用）。")
	g.L("//")
	g.L("// 此时 ClientID 为空、Conn 为 nil：public 方法里不要做定向推送。")
	g.L("func NewBackground(base context.Context, st *%s.Store) *ReqCtx {", st)
	g.L("\treturn &ReqCtx{Context: &%s.Context{Base: base}, Store: st}", inter)
	g.L("}")

	// 每个服务的身份字段名不同（devicemac / term_id / sn ...），
	// 按 bind 生成对应方法名，业务写 ctx.DeviceMac() 比 ctx.ClientID 更贴合语义。
	if r, ok := svc.BindRoute(); ok {
		// 统一成 ToXXX()：一看就知道是「按身份找/取」的方法。
		// bind_method 可整体覆盖（如连写字段 devicemac → ToDeviceMac）。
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

// emitHandlerPkg 生成 services/<svc>/handler 与 services/<svc>/handler/internal。
//
// 规则：
//   - 一个函数一个文件：每条入站路由一个文件，生命周期钩子各一个文件；
//   - 只有 handler.go（结构体 + 构造器 + Outbound）与 z_handler.go（注册胶水）例外；
//   - group 决定子目录；不写 group 平铺在 handler/ 下；
//   - internal/ 是自起子服务的落点，生成 .gitkeep 保证空目录入库。
func (e SkeletonEmitter) emitHandlerPkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/handler"
	incoming := svc.IncomingRoutes()
	desc := e.descFor(svc)

	out := []Artifact{}

	// ① handler.go：结构体 + 构造器 + 出站能力接口。业务可自由加字段。
	hf := goFile("handler")
	storePkg := hf.Use(svc.Pkg(p.Module) + "/store")
	hinter := hf.Use("github.com/lucas-sw/prism/pkg/interaction")
	if svc.Role != ir.RoleServer {
		hf.Use("context")
		hf.Use("google.golang.org/protobuf/proto")
	}

	hf.L("// Handler 承载本服务的全部业务方法（一个报文一个文件）。")
	hf.L("//")
	hf.L("// 这个类型归业务所有：prism gen 只在文件缺失时生成，之后可以自由加字段。")
	hf.L("type Handler struct {")
	hf.L("\tStore *%s.Store", storePkg)
	hf.L("\t// To 是运行时注入的默认查找：按 bind 字段的值精确匹配连接。")
	hf.L("\tTo func(clientID string) %s.Conn", hinter)
	hf.L("\t// Lookup 可替换「怎么找这个 client」；为 nil 时退回 To。")
	hf.L("\tLookup func(clientID string) %s.Conn", hinter)
	hf.L("}")
	hf.L("")
	hf.L("// Outbound 是本服务的出站能力（登录后注入）。")
	hf.L("//")
	hf.L("// 只有本服务能看到它：其他服务要拿就得 import 本包，")
	hf.L("// 而 services 之间互相 import 是红线。")
	if svc.Role == ir.RoleServer {
		hf.L("//")
		hf.L("// 服务端面对 N 台设备，必须显式选择目标，因此是 Router 而不是 Sender。")
		hf.L("// 形状直接复用 interaction.Router，保证与 assembly.Router() 可赋值。")
		hf.L("type Outbound = %s.Router", hinter)
	} else {
		hf.L("type Outbound interface {")
		hf.L("\t// Send 发一条单向报文。")
		hf.L("\tSend(ctx context.Context, cmd uint32, req proto.Message) error")
		hf.L("\t// Call 发一条请求并等待应答写入 resp。")
		hf.L("\tCall(ctx context.Context, cmd uint32, req, resp proto.Message) error")
		hf.L("}")
	}
	hf.L("")
	hf.L("// New 构造入站层并装配依赖。")
	hf.L("func New() *Handler {")
	hf.L("\treturn &Handler{Store: %s.New()}", storePkg)
	hf.L("}")
	hs, err := hf.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/handler.go", Content: hs, Policy: CreateIfMissing})

	// ② z_handler.go：纯生成胶水（分发 + 定向查找），每次覆盖。
	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")
	var pb, q string
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		q = g.Use(svc.Pkg(p.Module) + "/reqctx")
		g.Use("google.golang.org/protobuf/proto")
	}
	g.L("// Handlers 是命令号分发表：类型校验与错误语义由 interaction.NewHandlers 统一处理。")
	g.L("func (h *Handler) Handlers() map[uint32]%s.Handler {", inter)
	if len(incoming) == 0 {
		g.L("\treturn map[uint32]%s.Handler{}", inter)
	} else {
		// 分组实例在 Setup 时构造一次，由闭包持有。
		seen := map[string]bool{}
		for _, r := range incoming {
			d := r.Dir()
			if d == "" || seen[d] {
				continue
			}
			seen[d] = true
			alias := g.Use(svc.Pkg(p.Module) + "/handler/" + d)
			g.L("\t%sSvc := %s.New(h.Store)", alias, alias)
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
			g.L("\t\t\t\tctx := %s.New(c, h.Store, %s.To(h.lookup))", q, q)
			recv := "h"
			if r.Dir() != "" {
				recv = ir.Snake(r.Group) + "Svc"
			}
			if r.Unary() {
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
	g.L("")
	g.L("// SetTo 由 gen/boot 在 Setup 阶段注入（定向推送能力）。")
	g.L("func (h *Handler) SetTo(to func(clientID string) %s.Conn) { h.To = to }", inter)
	g.L("")
	g.L("// SetLookup 替换「按业务标识找连接」的方法。")
	g.L("func (h *Handler) SetLookup(fn func(clientID string) %s.Conn) { h.Lookup = fn }", inter)
	g.L("")
	g.L("// lookup 优先用业务注册的 Lookup，否则精确匹配。")
	g.L("func (h *Handler) lookup(clientID string) %s.Conn {", inter)
	g.L("\tif h.Lookup != nil {")
	g.L("\t\treturn h.Lookup(clientID)")
	g.L("\t}")
	g.L("\tif h.To != nil {")
	g.L("\t\treturn h.To(clientID)")
	g.L("\t}")
	g.L("\treturn nil")
	g.L("}")
	src, err := g.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/z_handler.go", Content: src, Policy: Overwrite})

	// ③ 生命周期钩子：一个函数一个文件。
	hooks := []struct {
		file  string
		build func(*goFileBuilder)
	}{
		{"on_start.go", func(b *goFileBuilder) {
			b.Use("context")
			b.L("// OnStart 在运行时启动前回调。")
			b.L("func (h *Handler) OnStart(ctx context.Context) error { return nil }")
		}},
		{"on_stop.go", func(b *goFileBuilder) {
			b.Use("context")
			b.L("// OnStop 在运行时停止后回调。")
			b.L("func (h *Handler) OnStop(ctx context.Context) error { return nil }")
		}},
		{"on_login.go", func(b *goFileBuilder) {
			b.Use("context")
			b.L("// OnLogin 在本端身份确立后回调，每次登录/重连各一次。")
			b.L("//")
			b.L("// 自起子服务在这里启动，保证「登录后」才开始发送；断线在 OnOffline 收尾。")
			b.L("//")
			b.L("// 接法（internal/example 是现成骨架）：")
			b.L("//")
			if svc.Role == ir.RoleServer {
				b.L("//\t// 服务端 out 是 Router：先选定设备再取 Sender。")
				b.L("//\tout.To(clientID)")
			} else {
				b.L("//\tif h.example == nil {")
				b.L("//\t\th.example = example.New(out)")
				b.L("//\t}")
				b.L("//\th.example.Start(ctx)")
			}
			b.L("func (h *Handler) OnLogin(ctx context.Context, clientID string, out Outbound) {}")
		}},
		{"on_offline.go", func(b *goFileBuilder) {
			b.L("// OnOffline 在连接断开后回调。")
			b.L("func (h *Handler) OnOffline(clientID string) {}")
		}},
		{"on_reply.go", func(b *goFileBuilder) {
			b.L("// OnReply 在本端发出的请求收到应答（或失败）后回调。")
			b.L("func (h *Handler) OnReply(cmd uint32, resp proto.Message, err error) {}")
			b.Use("google.golang.org/protobuf/proto")
		}},
	}
	for _, h := range hooks {
		hg := goFile("handler")
		b := &goFileBuilder{g: hg}
		h.build(b)
		content, err := hg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + h.file, Content: content, Policy: CreateIfMissing})
	}

	// ④ 业务方法：一个报文一个文件。
	//
	// 分组（group）会生成独立子包：Go 不允许跨目录给同一类型加方法，
	// 所以子包有自己的 Service 类型，注册表转发调用。
	for _, r := range incoming {
		fg := goFile("handler")
		fg.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		fg.Use(svc.Pkg(p.Module) + "/reqctx")
		recv := "h"
		if r.Dir() != "" {
			recv = "s"
		}
		fg.Raw(handlerMethods(recv, svc, desc, []ir.Route{r}))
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
		// 分组的 Service 类型与构造器写成 packet.go（子包内一个报文一个文件之外的类型文件）。
		if r.Dir() != "" {
			continue
		}
	}

	// ④b 每个分组的类型文件：Service + New（子包内只生成一次）。
	groups := map[string]bool{}
	for _, r := range incoming {
		g := r.Dir()
		if g == "" || groups[g] {
			continue
		}
		groups[g] = true
		gg := goFile(ir.Snake(r.Group))
		gg.Use(svc.Pkg(p.Module) + "/store")
		gg.L("// Package %s 是 %s 的业务分组。", ir.Snake(r.Group), r.Group)
		gg.L("//")
		gg.L("// 每个报文一个文件，方法挂在本类型的 Service 上。")
		gg.L("type Service struct {")
		gg.L("\tStore *store.Store")
		gg.L("}")
		gg.L("")
		gg.L("// New 构造分组服务。")
		gg.L("func New(st *store.Store) *Service { return &Service{Store: st} }")
		gsrc, err := gg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + g + "/" + g + ".go", Content: gsrc, Policy: CreateIfMissing})
	}

	// ⑤ wire.go：构造期接缝（仅首次生成，业务可改）。
	wire := goFile("handler")
	wire.Use("github.com/lucas-sw/prism/pkg/assembly")
	wire.L("// NewWith 由 gen/boot 在 assembly.Build 内回调：运行时核心已就绪、尚未收包。")
	wire.L("//")
	wire.L("// 需要构造期依赖（如配置、外部客户端）在这里注入；")
	wire.L("// 出站能力请等 OnLogin(ctx, clientID, out) 拿到。")
	wire.L("func NewWith(_ *assembly.Runtime) *Handler {")
	wire.L("\treturn New()")
	wire.L("}")
	wsrc, err := wire.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/wire.go", Content: wsrc, Policy: CreateIfMissing})

	// ⑥ internal/：自起子服务的落点。
	//
	// 生成两样东西：
	//   - sender.go：最小出站接口（handler 在 OnLogin 里把 Outbound 传进来）；
	//   - example/：骨架子服务，Start/Stop 由 OnLogin / OnOffline 调用。
	// 再放一个 .gitkeep，保证目录无论怎么删都还在。
	internalPkg := svc.Pkg(p.Module) + "/handler/internal"
	senderSrc := []byte(`// Package internal 是自起子服务的落点。
//
// 这里的服务由 handler 在登录后启动、断线时停止，
// 只依赖下面这个最小接口，不依赖 assembly、也不依赖 p 包。
package internal

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// Sender 是自起子服务需要的最小出站能力。
//
// handler 层在 OnLogin(ctx, clientID, out) 里拿到的 Outbound 与它签名一致，
// 直接传进来即可。
type Sender interface {
	// Send 发一条单向报文。
	Send(ctx context.Context, cmd uint32, req proto.Message) error
	// Call 发一条请求并等待应答写入 resp。
	Call(ctx context.Context, cmd uint32, req, resp proto.Message) error
}
`)
	out = append(out, Artifact{Path: dir + "/internal/sender.go", Content: senderSrc, Policy: CreateIfMissing})

	exampleSrc := []byte(`// Package example 是自起子服务骨架。
//
// 复制这个目录改成你的业务子服务（如 downloader、scanner），
// 然后在 OnLogin 里 New + Start、在 OnOffline 里 Stop。
package example

import (
	"context"
	"log/slog"
	"sync"

	"` + internalPkg + `"
)

// Service 是一个随登录启动、随断线停止的后台服务。
type Service struct {
	send ` + `internal.Sender

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

// New 注入出站能力。
func New(s ` + `internal.Sender) *Service { return &Service{send: s} }

// Start 在 OnLogin 里调用：登录成功后开始工作。
func (s *Service) Start(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)

	s.mu.Lock()
	s.cancel = cancel
	s.done = make(chan struct{})
	done := s.done
	s.mu.Unlock()

	go func() {
		defer close(done)
		s.run(ctx)
	}()
}

// Stop 在 OnOffline 里调用：断线或重登前停止。
func (s *Service) Stop() {
	s.mu.Lock()
	cancel, done := s.cancel, s.done
	s.cancel, s.done = nil, nil
	s.mu.Unlock()

	if cancel == nil {
		return
	}
	cancel()
	if done != nil {
		<-done
	}
}

// run 是骨架：换成你的循环（扫描、拉包、上报……）。
func (s *Service) run(ctx context.Context) {
	slog.Info("example subservice started")
	<-ctx.Done() // 骨架：这里写 for { select { case <-ctx.Done(): return ... } }
	slog.Info("example subservice stopped")
}
`)
	out = append(out, Artifact{Path: dir + "/internal/example/example.go", Content: exampleSrc, Policy: CreateIfMissing})
	out = append(out, Artifact{Path: dir + "/internal/.gitkeep", Content: []byte(""), Policy: CreateIfMissing})

	return out, nil
}

// goFileBuilder 是生命周期钩子模板的轻量包装（避免重复写 goFile 调用）。
type goFileBuilder struct {
	g *codegen.GoFile
}

// Use 声明依赖并返回别名。
func (b *goFileBuilder) Use(pkg string) string { return b.g.Use(pkg) }

// L 追加一行代码。
func (b *goFileBuilder) L(format string, args ...any) { b.g.L(format, args...) }

// handlerMethods 生成一组入站方法（handler 侧：校验 + 转换 + 调 service）。
func handlerMethods(recv string, svc ir.Service, desc *codec.ProtoDesc, routes []ir.Route) string {
	typ := "Handler"
	if recv == "s" {
		typ = "Service"
	}
	var b strings.Builder
	for _, r := range routes {
		if r.Model(svc.Role) == ir.ModelRecvOnly {
			fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务）。\n", r.Name, r.Req)
			fmt.Fprintf(&b, "func (%s *%s) %s(ctx *reqctx.ReqCtx, req *pb.%s) error {\n", recv, typ, r.Name, ir.GoIdent(r.Req))
			fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n\treturn nil\n}\n\n")
			continue
		}
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务，数据访问用 ctx.Store）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (%s *%s) %s(ctx *reqctx.ReqCtx, req *pb.%s) (*pb.%s, error) {\n", recv, typ, r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n")
		fmt.Fprintf(&b, "\tout := &pb.%s{}\n", ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\treturn out, nil\n}\n\n")
	}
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
		// 分组路由的方法挂在子包 Service 上；API 层负责构造并调用。
		recv := "a.h"
		if d := r.Dir(); d != "" {
			recv = ir.Snake(r.Group) + ".New(a.h.Store)"
		}
		g.L("")
		g.L("// %s 由 public 路由生成：无入站连接，身份为空。", r.Name)
		if r.Unary() {
			g.L("func (a *API) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, ir.GoIdent(r.Req))
			g.L("\treturn %s.%s(%s.NewBackground(ctx, a.h.Store), req)", recv, r.Name, q)
			g.L("}")
			continue
		}
		g.L("func (a *API) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {",
			r.Name, pb, ir.GoIdent(r.Req), pb, ir.GoIdent(r.Resp))
		g.L("\treturn %s.%s(%s.NewBackground(ctx, a.h.Store), req)", recv, r.Name, q)
		g.L("}")
	}
	return g.Bytes()
}

// fieldParam 是一个可直接作为 Go 参数的 proto 字段。
type fieldParam struct {
	name   string // 参数名（小驼峰）
	goName string // 导出名（与 proto 字段同名）
	goType string
}

// fieldParams 把消息的标量字段转成 Go 参数列表。
//
// 只处理标量与 repeated 标量；消息/映射/oneof 成员不参与，
// 这类字段由 handler 自行处理（保持 service 层不依赖 proto）。
func fieldParams(desc *codec.ProtoDesc, msgName string) []fieldParam {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[msgName]
	if !ok {
		return nil
	}
	var out []fieldParam
	for _, f := range m.Fields {
		if f.Oneof != "" {
			continue
		}
		t, ok := scalarGoType(f.Type)
		if !ok {
			continue
		}
		if f.Repeated {
			t = "[]" + t
		}
		out = append(out, fieldParam{
			name:   lowerFirst(ir.GoIdent(f.Name)),
			goName: ir.GoIdent(f.Name),
			goType: t,
		})
	}
	return out
}

// scalarGoType 把 protobuf 标量类型映射成 Go 类型；非标量返回 false。
func scalarGoType(t string) (string, bool) {
	switch t {
	case "STRING":
		return "string", true
	case "BOOL":
		return "bool", true
	case "BYTES":
		return "[]byte", true
	case "DOUBLE":
		return "float64", true
	case "FLOAT":
		return "float32", true
	case "INT32", "SINT32", "SFIXED32", "ENUM":
		return "int32", true
	case "UINT32", "FIXED32":
		return "uint32", true
	case "INT64", "SINT64", "SFIXED64":
		return "int64", true
	case "UINT64", "FIXED64":
		return "uint64", true
	}
	return "", false
}

// lowerFirst 把导出名转成参数名。
func lowerFirst(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

// paramSuffix 拼出 ", a T, b U"。
func paramSuffix(ps []fieldParam) string {
	var b strings.Builder
	for _, p := range ps {
		b.WriteString(", ")
		b.WriteString(p.name)
		b.WriteString(" ")
		b.WriteString(p.goType)
	}
	return b.String()
}
