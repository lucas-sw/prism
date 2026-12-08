package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// SkeletonEmitter 生成 services/<svc>/ 的业务骨架。
//
// 所有产物策略均为 CreateIfMissing：已存在则一字节不动，
// 这是「手写代码永不被覆盖」的机制保证（而非约定）。
type SkeletonEmitter struct {
	// Descs 是协议名 → 描述（用于推导消息类型）。
	Descs map[string]*codec.ProtoDesc
}

// Name 实现 Emitter。
func (SkeletonEmitter) Name() string { return "skeleton" }

// descFor 返回该服务的协议描述。
func (e SkeletonEmitter) descFor(svc ir.Service) *codec.ProtoDesc {
	if e.Descs == nil {
		return nil
	}
	return e.Descs[protoStem(svc.Proto)]
}

// Emit 实现 Emitter。
func (e SkeletonEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	var out []Artifact
	for _, svc := range sortedService(p) {
		files, err := e.emitServiceTree(p, svc)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", svc.Name, err)
		}
		out = append(out, files...)
	}
	return out, nil
}

// apiPolicy 决定 api.go 的落盘策略。
//
// 有 public 路由时它是纯生成物（public 方法随契约变），每次覆盖；
// 否则交给业务手写，只在缺失时生成骨架。
func apiPolicy(svc ir.Service) Policy {
	if len(svc.PublicRoutes()) > 0 {
		return Overwrite
	}
	return CreateIfMissing
}

// emitServiceTree 生成一个服务的四层骨架。
func (e SkeletonEmitter) emitServiceTree(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name

	store, err := e.emitStorePkg(p, svc)
	if err != nil {
		return nil, err
	}
	reqctx, err := emitReqCtx(p, svc)
	if err != nil {
		return nil, err
	}
	api, err := e.emitAPI(p, svc)
	if err != nil {
		return nil, err
	}
	hFiles, err := e.emitHandlerPkg(p, svc)
	if err != nil {
		return nil, err
	}

	out := []Artifact{
		{Path: dir + "/store/store.go", Content: store, Policy: CreateIfMissing},
		{Path: dir + "/reqctx/reqctx.go", Content: reqctx, Policy: Overwrite},
		{Path: dir + "/api.go", Content: api, Policy: apiPolicy(svc)},
	}
	out = append(out, hFiles...)
	return out, nil
}

// emitService 生成单个服务的骨架文件。
func (e SkeletonEmitter) emitService(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name
	handler, err := e.emitHandler(p, svc)
	if err != nil {
		return nil, err
	}
	api, err := emitAPI(svc)
	if err != nil {
		return nil, err
	}
	logic, err := e.emitLogic(p, svc)
	if err != nil {
		return nil, err
	}
	store, err := emitStore(svc)
	if err != nil {
		return nil, err
	}
	return []Artifact{
		{Path: dir + "/handler.go", Content: handler, Policy: CreateIfMissing},
		{Path: dir + "/api.go", Content: api, Policy: apiPolicy(svc)},
		{Path: dir + "/logic.go", Content: logic, Policy: CreateIfMissing},
		{Path: dir + "/store.go", Content: store, Policy: CreateIfMissing},
	}, nil
}

// emitHandler 生成协议接入层：把 interaction.Handler 转成强类型调用。
func (e SkeletonEmitter) emitHandler(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	incoming := svc.IncomingRoutes()
	pb := ""
	g.Use("context")
	if len(incoming) > 0 {
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	}

	g.L("// Service 是服务 %s 的协议接入实现。", svc.Name)
	g.L("type Service struct {")
	g.L("\tLogic *Logic")
	g.L("}")
	g.L("")
	g.L("// New 构造服务实现。")
	g.L("func New() *Service { return &Service{Logic: NewLogic()} }")
	g.L("")

	// 入站命令的强类型方法：签名由契约决定，不含任何协议细节。
	//
	// 命令号映射、interaction.Handler 适配与类型断言全部在 gen/boot/<svc>/
	// 生成（见 emitHandlers），services/ 只承载业务。
	for _, r := range incoming {
		g.L("// %s 处理 %s 请求。", r.Name, r.Req)
		if r.Model(svc.Role) == ir.ModelRecvOnly {
			g.L("func (s *Service) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, r.Req)
			g.L("\treturn s.Logic.%s(ctx, req)", r.Name)
			g.L("}")
		} else {
			// 注释说明回包语义，避免新用户误以为超时是框架问题。
			g.L("// 注意：返回 (nil, err) 不会向对端回包（对端将等待超时）。")
			g.L("// 如需返回业务错误码，请返回 (&%s.%s{...}, err)。", pb, r.Resp)
			g.L("func (s *Service) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {", r.Name, pb, r.Req, pb, r.Resp)
			g.L("\treturn s.Logic.%s(ctx, req)", r.Name)
			g.L("}")
		}
		g.L("")
	}

	if svc.Role == ir.RoleServer {
		g.L("// OnOnline 在设备完成登录绑定时回调（可选）。")
		g.L("func (s *Service) OnOnline(clientID string) {}")
		g.L("")
		g.L("// OnOffline 在设备断连时回调（可选）。")
		g.L("func (s *Service) OnOffline(clientID string) {}")
		g.L("")
	}
	g.L("// OnStart 在运行时启动前回调。")
	g.L("func (s *Service) OnStart(ctx context.Context) error { return nil }")
	g.L("")
	g.L("// OnStop 在运行时停止后回调。")
	g.L("func (s *Service) OnStop(ctx context.Context) error { return nil }")

	return g.Bytes()
}

// emitAPI 生成对外门面。
func emitAPI(svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	g.L("// API 是服务 %s 对外暴露的能力（其他服务经 p.%s 调用）。", svc.Name, ir.GoIdent(svc.Name))
	g.L("type API struct {")
	g.L("\timpl *Logic")
	g.L("}")
	g.L("")
	g.L("// NewAPI 构造对外门面。")
	g.L("func NewAPI(impl *Logic) *API {")
	g.L("\tif impl == nil {")
	g.L("\t\timpl = NewLogic()")
	g.L("\t}")
	g.L("\treturn &API{impl: impl}")
	g.L("}")
	g.L("")
	g.L("// Version 返回服务版本（示例方法：继续补充导出方法即可被 p.%s 调用）。", ir.GoIdent(svc.Name))
	g.L("func (a *API) Version() string { return \"v1\" }")
	return g.Bytes()
}

// emitLogic 生成领域逻辑骨架：默认回填同名 string / 整型字段。
func (e SkeletonEmitter) emitLogic(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	incoming := svc.IncomingRoutes()
	pb := ""
	if len(incoming) > 0 {
		g.Use("context")
		pb = g.UseAs(ProtoPkgModule(p, svc.Proto), "pb")
	}
	g.L("// Logic 承载业务逻辑，并持有本服务独占的 Store。")
	g.L("type Logic struct {")
	g.L("\tStore *Store")
	g.L("}")
	g.L("")
	g.L("// NewLogic 构造业务逻辑（装配本服务的 cache）。")
	g.L("func NewLogic() *Logic { return &Logic{Store: NewStore()} }")
	g.L("")

	for _, r := range incoming {
		if r.Model(svc.Role) == ir.ModelRecvOnly {
			g.L("// %s 处理 %s。", r.Name, r.Req)
			g.L("func (l *Logic) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, r.Req)
			g.L("\t_ = req")
			g.L("\treturn nil")
			g.L("}")
			g.L("")
			continue
		}
		// 默认空实现：契约写完即可跑通收发，业务语义留待填充。
		g.L("// %s 处理 %s。", r.Name, r.Req)
		g.L("func (l *Logic) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {", r.Name, pb, r.Req, pb, r.Resp)
		g.L("\t_ = req")
		g.L("\tout := &%s.%s{}", pb, ir.GoIdent(r.Resp))
		g.L("\treturn out, nil")
		g.L("}")
		g.L("")
	}
	return g.Bytes()
}

// emitStore 生成数据访问骨架。
func emitStore(svc ir.Service) ([]byte, error) {
	g := goFile(svc.Name)
	cachePkg := g.Use("github.com/lucas-sw/prism/pkg/cache")

	// 缓存参数来自契约 [cache]；未写的项用框架默认值。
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

	g.L("// Store 是本服务独占的数据访问层：每个服务一份实例，互不共享。")
	g.L("//")
	g.L("// 参数来自契约里的 [cache] / [db]，改契约重新 gen 即可，不用改这里。")
	g.L("type Store struct {")
	g.L("\tCache *%s.Store // nil 表示契约未启用 [cache]", cachePkg)
	if svc.DB.Enabled {
		dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
		g.L("\tDB    *%s.DB", dbPkg)
	}
	g.L("}")
	g.L("")
	g.L("// NewStore 构造本服务的数据访问层。")
	g.L("func NewStore() *Store {")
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
	g.L("// Save 写入一个键（示例：替换为真实业务）。")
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

// prefixComma 把参数列表拼成 ", a, b" 形式（为空时返回空串）。
func prefixComma(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return ", " + strings.Join(args, ", ")
}

// echoPair 是请求字段 → 响应同名字段。
type echoPair struct{ req, resp string }
