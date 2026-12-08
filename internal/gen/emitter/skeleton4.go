package emitter

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件生成 V1 的四层服务骨架：
//
//	services/<svc>/
//	├── api.go              package <svc>   对外契约（其他服务经 p.<Service> 调用）
//	├── reqctx/reqctx.go    package reqctx  请求上下文：内嵌 interaction.Context + Store
//	├── store/store.go      package store   服务独占的 cache / db
//	├── service/service.go  package service 业务层（普通参数，不碰 proto）
//	└── handler/handler.go  package handler 协议入站层（按契约 file 键拆文件）
//
// 依赖方向：store ← service ← handler；reqctx 依赖 store；
// api 依赖 service。没有反向依赖，也没有环。

// groupByFile 按契约 file 键把入站路由分组（顺序稳定）。
func groupByFile(routes []ir.Route) ([]string, map[string][]ir.Route) {
	byFile := map[string][]ir.Route{}
	var order []string
	for _, r := range routes {
		f := r.Handler
		if f == "" {
			f = "default"
		}
		if _, ok := byFile[f]; !ok {
			order = append(order, f)
		}
		byFile[f] = append(byFile[f], r)
	}
	sort.Strings(order)
	return order, byFile
}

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

// emitHandlerPkg 生成 services/<svc>/handler：协议入站层 + 统一注册实现。
//
// 契约 file 键决定方法落在哪个文件；不写则归入 handler.go，
// 与统一实现（结构体 + Handlers 注册）同文件，天然不冲突。
func (e SkeletonEmitter) emitHandlerPkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/handler"
	incoming := svc.IncomingRoutes()
	order, byFile := groupByFile(incoming)
	desc := e.descFor(svc)

	// 结构体与构造器放到 handler.go（CreateIfMissing，归业务维护）：
	// 业务往往要往 Handler 上加自己的字段（如 ota 运行时），放在每次覆盖的
	// z_handler.go 里会被下一次 prism gen 抹掉。
	hf := goFile("handler")
	storePkg := hf.Use(p.Module + "/services/" + svc.Name + "/store")
	hinter := hf.Use("github.com/lucas-sw/prism/pkg/interaction")

	hf.L("// Handler 承载本服务的全部入站处理（按契约 file 键分文件）。")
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
	hf.L("// New 构造入站层并装配依赖。")
	hf.L("func New() *Handler {")
	hf.L("\treturn &Handler{Store: %s.New()}", storePkg)
	hf.L("}")
	hf.L("")
	hf.L("// SetTo 由 gen/boot 在 Setup 阶段注入（定向推送能力）。")
	hf.L("func (h *Handler) SetTo(to func(clientID string) %s.Conn) { h.To = to }", hinter)
	hf.L("")
	hf.L("// SetLookup 替换「按业务标识找连接」的方法。")
	hf.L("//")
	hf.L("// 默认按 bind 字段的取值精确匹配；需要前缀/大小写/别名等规则时，")
	hf.L("// 在 OnStart 里注册自己的实现即可，例如：")
	hf.L("//")
	hf.L("//\th.SetLookup(func(id string) interaction.Conn { return h.To(strings.ToUpper(id)) })")
	hf.L("func (h *Handler) SetLookup(fn func(clientID string) %s.Conn) { h.Lookup = fn }", hinter)
	hf.L("")
	hf.L("// lookup 优先用业务注册的 Lookup，否则精确匹配。")
	hf.L("func (h *Handler) lookup(clientID string) %s.Conn {", hinter)
	hf.L("\tif h.Lookup != nil {")
	hf.L("\t\treturn h.Lookup(clientID)")
	hf.L("\t}")
	hf.L("\tif h.To != nil {")
	hf.L("\t\treturn h.To(clientID)")
	hf.L("\t}")
	hf.L("\treturn nil")
	hf.L("}")

	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")

	var pb, q string
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		q = g.Use(p.Module + "/services/" + svc.Name + "/reqctx")
		g.Use("google.golang.org/protobuf/proto")
	}

	g.L("// Handlers 是命令号分发表：类型校验与错误语义由 interaction.NewHandlers 统一处理。")
	g.L("func (h *Handler) Handlers() map[uint32]%s.Handler {", inter)
	if len(incoming) == 0 {
		// 没有入站路由的服务也要有这张空表：Setup 统一返回 impl.Handlers()。
		g.L("\treturn map[uint32]%s.Handler{}", inter)
	} else {
		g.L("\treturn %s.NewHandlers([]%s.HandlerSpec{", inter, inter)
		for _, r := range incoming {
			g.L("\t\t{")
			g.L("\t\t\tCmd: %s.Cmd%s,", pb, ir.GoIdent(r.Name))
			g.L("\t\t\tNew: func() proto.Message { return &%s.%s{} },", pb, ir.GoIdent(r.Req))
			g.L("\t\t\tHandle: func(c *%s.Context, m proto.Message) error {", inter)
			g.L("\t\t\t\tctx := %s.New(c, h.Store, %s.To(h.lookup))", q, q)
			if r.Unary() {
				g.L("\t\t\t\treturn h.%s(ctx, m.(*%s.%s))", r.Name, pb, ir.GoIdent(r.Req))
			} else {
				g.L("\t\t\t\tres, err := h.%s(ctx, m.(*%s.%s))", r.Name, pb, ir.GoIdent(r.Req))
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
	// handler.go 是纯生成物：路由变了注册表必须跟着变，因此每次覆盖。
	// handler.go 是结构体与构造器：业务可自由加字段，只在首次生成。
	hs, err := hf.Bytes()
	if err != nil {
		return nil, err
	}
	out := []Artifact{
		{Path: dir + "/handler.go", Content: hs, Policy: CreateIfMissing},
		{Path: dir + "/z_handler.go", Content: src, Policy: Overwrite},
	}

	// 生命周期与业务方法都是手写物：仅首次生成。
	life := goFile("handler")
	life.Use("context")
	if svc.Role == ir.RoleServer {
		life.L("// OnOnline 在设备完成登录绑定时回调（可选）。")
		life.L("func (h *Handler) OnOnline(clientID string) {}")
		life.L("")
		life.L("// OnOffline 在设备断连时回调（可选）。")
		life.L("func (h *Handler) OnOffline(clientID string) {}")
		life.L("")
	}
	life.L("// OnStart 在运行时启动前回调。")
	life.L("func (h *Handler) OnStart(ctx context.Context) error { return nil }")
	life.L("")
	life.L("// OnStop 在运行时停止后回调。")
	life.L("func (h *Handler) OnStop(ctx context.Context) error { return nil }")
	life.L("")
	life.L("// OnReply 在本端发出的请求收到应答（或失败）后回调。")
	life.L("//")
	life.L("// 周期任务与单发都不会进 handler，业务要感知结果就写在这里。")
	life.L("func (h *Handler) OnReply(cmd uint32, resp proto.Message, err error) {}")
	life.Use("google.golang.org/protobuf/proto")
	lsrc, err := life.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/lifecycle.go", Content: lsrc, Policy: CreateIfMissing})

	// wire.go 是「构造期注入」的接缝：gen/boot 在 assembly.Build 内回调它，
	// 此时运行时核心（Egress/ClientConn/Sender）已就绪但尚未收包。
	// 只首次生成，之后由业务改写，取代「先 New 再 SetXxx」的补丁式注入。
	wire := goFile("handler")
	wire.Use("github.com/lucas-sw/prism/pkg/assembly")
	wire.L("// NewWith 由 gen/boot 在 assembly.Build 内回调：此刻运行时核心已就绪")
	wire.L("// （Egress / ClientConn / Sender 可用），但还没开始收包。")
	wire.L("//")
	wire.L("// 需要出站能力的业务模块在这里注入，例如：")
	wire.L("//")
	wire.L("//\tfunc NewWith(rt *assembly.Runtime) *Handler {")
	wire.L("//\t\th := New()")
	wire.L("//\t\th.ota.notifier = rt.Sender()")
	wire.L("//\t\treturn h")
	wire.L("//\t}")
	wire.L("func NewWith(_ *assembly.Runtime) *Handler {")
	wire.L("\treturn New()")
	wire.L("}")
	wsrc, err := wire.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/wire.go", Content: wsrc, Policy: CreateIfMissing})

	for _, file := range order {
		routes, ok := byFile[file]
		if !ok {
			continue
		}
		fg := goFile("handler")
		fg.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		fg.Use(p.Module + "/services/" + svc.Name + "/reqctx")
		fg.Raw(handlerMethods(p, svc, desc, routes))
		fsrc, err := fg.Bytes()
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: dir + "/" + file + ".go", Content: fsrc, Policy: CreateIfMissing})
	}
	return out, nil
}

// handlerMethods 生成一组入站方法（handler 侧：校验 + 转换 + 调 service）。
func handlerMethods(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc, routes []ir.Route) string {
	var b strings.Builder
	for _, r := range routes {
		if r.Model(svc.Role) == ir.ModelRecvOnly {
			fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务）。\n", r.Name, r.Req)
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx *reqctx.ReqCtx, req *pb.%s) error {\n", r.Name, ir.GoIdent(r.Req))
			fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n\treturn nil\n}\n\n")
			continue
		}
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务，数据访问用 ctx.Store）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx *reqctx.ReqCtx, req *pb.%s) (*pb.%s, error) {\n", r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n")
		fmt.Fprintf(&b, "\tout := &pb.%s{}\n", ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\treturn out, nil\n}\n\n")
	}
	return b.String()
}

// emitAPI 生成 services/<svc>/api.go：对外契约。
func (e SkeletonEmitter) emitAPI(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	storePkg := g.Use(p.Module + "/services/" + svc.Name + "/store")
	g.L("// API 是服务 %s 对外暴露的能力（其他服务经 p.%s 调用）。", svc.Name, ir.GoIdent(svc.Name))
	g.L("type API struct {")
	g.L("\tStore *%s.Store", storePkg)
	g.L("}")
	g.L("")
	g.L("// NewAPI 构造对外门面。")
	g.L("func NewAPI(st *%s.Store) *API {", storePkg)
	g.L("\tif st == nil {")
	g.L("\t\tst = %s.New()", storePkg)
	g.L("\t}")
	g.L("\treturn &API{Store: st}")
	g.L("}")
	g.L("")
	g.L("// Version 返回服务版本（示例方法：继续补充导出方法即可被 p.%s 调用）。", ir.GoIdent(svc.Name))
	g.L("func (a *API) Version() string { return \"v1\" }")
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
