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
		f := r.File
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
	g.L("// ReqCtx 是 handler 的第一个参数。")
	g.L("type ReqCtx struct {")
	g.L("\t*%s.Context", inter)
	g.L("\tStore *%s.Store", st)
	g.L("}")
	g.L("")
	g.L("// New 构造请求上下文。")
	g.L("func New(c *%s.Context, st *%s.Store) *ReqCtx {", inter, st)
	g.L("\treturn &ReqCtx{Context: c, Store: st}")
	g.L("}")
	return g.Bytes()
}

// emitServicePkg 生成 services/<svc>/service：业务层，只收普通参数。
func (e SkeletonEmitter) emitServicePkg(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/service"
	storePkg := ""

	g := goFile("service")
	storePkg = g.Use(p.Module + "/services/" + svc.Name + "/store")
	g.L("// Service 承载业务逻辑：只收普通参数，不依赖 proto。")
	g.L("type Service struct {")
	g.L("\tStore *%s.Store", storePkg)
	g.L("}")
	g.L("")
	g.L("// New 构造业务层（装配本服务的数据访问层）。")
	g.L("func New(store *%s.Store) *Service {", storePkg)
	g.L("\treturn &Service{Store: store}")
	g.L("}")
	src, err := g.Bytes()
	if err != nil {
		return nil, err
	}
	out := []Artifact{{Path: dir + "/service.go", Content: src, Policy: Overwrite}}

	incoming := svc.IncomingRoutes()
	order, byFile := groupByFile(incoming)
	desc := e.descFor(svc)

	emit := func(file string, routes []ir.Route, core bool) error {
		fg := goFile("service")
		fg.Use("context")
		if core {
			// 默认组与 Service 定义同文件：重复声明要去掉
			fg.Raw(serviceMethods(desc, routes))
		} else {
			fg.Raw(serviceMethods(desc, routes))
		}
		fsrc, err := fg.Bytes()
		if err != nil {
			return err
		}
		if file == "handler" && core {
			// 默认组并入 service.go 单独文件会与 Service 定义重复，这里仍用独立文件
		}
		out = append(out, Artifact{Path: dir + "/" + file + ".go", Content: fsrc, Policy: CreateIfMissing})
		return nil
	}
	for _, file := range order {
		if err := emit(file, byFile[file], false); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// serviceMethods 生成一组业务方法 + 返回结构体。
func serviceMethods(desc *codec.ProtoDesc, routes []ir.Route) string {
	var b strings.Builder
	for _, r := range routes {
		params := fieldParams(desc, r.Req)
		args := make([]fieldParam, 0, len(params))
		args = append(args, params...)
		sig := paramSuffix(args)
		if r.Unary() {
			fmt.Fprintf(&b, "// %s 处理 %s 的业务（骨架：尚未实现）。\n", r.Name, r.Req)
			fmt.Fprintf(&b, "func (s *Service) %s(ctx context.Context%s) error {\n", r.Name, sig)
			fmt.Fprintf(&b, "\t_ = ctx\n")
			for _, pr := range args {
				fmt.Fprintf(&b, "\t_ = %s\n", pr.name)
			}
			fmt.Fprintf(&b, "\treturn nil\n}\n\n")
			continue
		}
		result := r.Name + "Result"
		fmt.Fprintf(&b, "// %s 是 %s 的业务返回值。\n", result, r.Name)
		fmt.Fprintf(&b, "type %s struct {\n", result)
		for _, rf := range fieldParams(desc, r.Resp) {
			fmt.Fprintf(&b, "\t%s %s\n", rf.goName, rf.goType)
		}
		fmt.Fprintf(&b, "}\n\n")
		fmt.Fprintf(&b, "// %s 处理 %s 的业务（骨架：尚未实现）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (s *Service) %s(ctx context.Context%s) (%s, error) {\n", r.Name, sig, result)
		fmt.Fprintf(&b, "\t_ = ctx\n")
		for _, pr := range args {
			fmt.Fprintf(&b, "\t_ = %s\n", pr.name)
		}
		fmt.Fprintf(&b, "\tvar out %s\n\treturn out, nil\n}\n\n", result)
	}
	return b.String()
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

	g := goFile("handler")
	storePkg := g.Use(p.Module + "/services/" + svc.Name + "/store")
	svcpkg := g.Use(p.Module + "/services/" + svc.Name + "/service")

	var pb, inter, q string
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
		inter = g.Use("github.com/lucas-sw/prism/pkg/interaction")
		q = g.Use(p.Module + "/services/" + svc.Name + "/reqctx")
		g.Use("fmt")
	}

	g.L("// Handler 承载本服务的全部入站处理（按契约 file 键分文件）。")
	g.L("type Handler struct {")
	g.L("\tStore *%s.Store", storePkg)
	g.L("\tSvc   *%s.Service", svcpkg)
	g.L("}")
	g.L("")
	g.L("// New 构造入站层并装配依赖。")
	g.L("func New() *Handler {")
	g.L("\tst := %s.New()", storePkg)
	g.L("\treturn &Handler{Store: st, Svc: %s.New(st)}", svcpkg)
	g.L("}")

	if len(incoming) > 0 {
		g.L("")
		g.L("// Handlers 把强类型方法适配成命令号分发表（统一实现，业务不用写）。")
		g.L("func (h *Handler) Handlers() map[uint32]%s.Handler {", inter)
		g.L("\tm := map[uint32]%s.Handler{}", inter)
		for _, r := range incoming {
			g.L("\tm[%s.Cmd%s] = func(c *%s.Context) error {", pb, ir.GoIdent(r.Name), inter)
			g.L("\t\treq, ok := c.Req.(*%s.%s)", pb, r.Req)
			g.L("\t\tif !ok {")
			g.L("\t\t\treturn fmt.Errorf(%s, c.Req)", quote("unexpected request for "+r.Req+": %T"))
			g.L("\t\t}")
			g.L("\t\tctx := %s.New(c, h.Store)", q)
			if r.Unary() {
				g.L("\t\treturn h.%s(ctx, req)", r.Name)
			} else {
				g.L("\t\tres, err := h.%s(ctx, req)", r.Name)
				g.L("\t\tif err != nil {")
				g.L("\t\t\tc.Err = err")
				g.L("\t\t}")
				g.L("\t\tc.Resp = res")
				g.L("\t\treturn err")
			}
			g.L("\t}")
		}
		g.L("\treturn m")
		g.L("}")
	}

	src, err := g.Bytes()
	if err != nil {
		return nil, err
	}
	// handler.go 是纯生成物：路由变了注册表必须跟着变，因此每次覆盖。
	out := []Artifact{{Path: dir + "/handler.go", Content: src, Policy: Overwrite}}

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
	lsrc, err := life.Bytes()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/lifecycle.go", Content: lsrc, Policy: CreateIfMissing})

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
		if r.Unary() {
			fmt.Fprintf(&b, "// %s 处理 %s（骨架：校验后交给业务层）。\n", r.Name, r.Req)
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx *reqctx.ReqCtx, req *pb.%s) error {\n", r.Name, r.Req)
			fmt.Fprintf(&b, "\t_ = req\n\treturn nil\n}\n\n")
			continue
		}
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：校验后交给业务层）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx *reqctx.ReqCtx, req *pb.%s) (*pb.%s, error) {\n", r.Name, r.Req, r.Resp)
		params := fieldParams(desc, r.Req)
		args := []string{"ctx.Context.Ctx()"}
		for _, pr := range params {
			args = append(args, "req.Get"+pr.goName+"()")
		}
		fmt.Fprintf(&b, "\tres, err := h.Svc.%s(%s)\n", r.Name, strings.Join(args, ", "))
		fmt.Fprintf(&b, "\tif err != nil {\n\t\treturn nil, err\n\t}\n")
		fmt.Fprintf(&b, "\tout := &pb.%s{\n", r.Resp)
		for _, rf := range fieldParams(desc, r.Resp) {
			fmt.Fprintf(&b, "\t\t%s: res.%s,\n", rf.goName, rf.goName)
		}
		fmt.Fprintf(&b, "\t}\n\treturn out, nil\n}\n\n")
	}
	return b.String()
}

// emitAPI 生成 services/<svc>/api.go：对外契约。
func (e SkeletonEmitter) emitAPI(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	svcpkg := g.Use(p.Module + "/services/" + svc.Name + "/service")
	g.L("// API 是服务 %s 对外暴露的能力（其他服务经 p.%s 调用）。", svc.Name, ir.GoIdent(svc.Name))
	g.L("type API struct {")
	g.L("\tsvc *%s.Service", svcpkg)
	g.L("}")
	g.L("")
	g.L("// NewAPI 构造对外门面。")
	g.L("func NewAPI(svc *%s.Service) *API {", svcpkg)
	g.L("\treturn &API{svc: svc}")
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
