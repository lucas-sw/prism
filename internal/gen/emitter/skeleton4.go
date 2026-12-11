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
//	├── infra/                    框架中间件：一个工具一个单例文件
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

// emitToolsPkgs 为每个启用的工具生成独立包。
//
//	cache/cache.go     单例 + 泛型 Set/Get/GetOrSet（覆盖）
//	cache/key.go       键构造示例（首次生成，归业务）
//	cache/cmodel.go    类型与 TTL 示例（首次生成，归业务）
//	fileproxy/fileproxy.go  代理单例访问器（覆盖）
//	db/db.go           数据库单例（覆盖）
func (e SkeletonEmitter) emitToolsPkgs(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	var out []Artifact

	if svc.Cache.Enabled {
		files, err := emitCachePkg(svc)
		if err != nil {
			return nil, err
		}
		out = append(out, files...)
	}
	if svc.DB.Enabled || len(p.SQL[svc.Name]) > 0 {
		f, err := emitDBFile(p, svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: "services/" + svc.Name + "/db/db.go", Content: f, Policy: Overwrite})
	}
	if svc.FileProxy.Enabled {
		f, err := emitFileProxyFile(svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: "services/" + svc.Name + "/fileproxy/fileproxy.go", Content: f, Policy: Overwrite})
	}
	return out, nil
}

// emitCachePkg 生成 cache 包：cache.go（覆盖）+ key.go / cmodel.go（首建）。
func emitCachePkg(svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name + "/cache"

	main, err := emitCacheMain(svc)
	if err != nil {
		return nil, err
	}
	keyFile, err := emitCacheKeys(svc)
	if err != nil {
		return nil, err
	}
	modelFile, err := emitCacheModel(svc)
	if err != nil {
		return nil, err
	}
	return []Artifact{
		{Path: dir + "/cache.go", Content: main, Policy: Overwrite},
		{Path: dir + "/key.go", Content: keyFile, Policy: CreateIfMissing},
		{Path: dir + "/cmodel.go", Content: modelFile, Policy: CreateIfMissing},
	}, nil
}

// emitCacheMain 生成 cache/cache.go：单例 + 泛型读写。
func emitCacheMain(svc ir.Service) ([]byte, error) {
	g := goFile("cache")
	pkgcache := g.UseAs("github.com/lucas-sw/prism/pkg/cache", "pkgcache")
	g.Use("encoding/json")
	g.Use("errors")
	g.Use("reflect")
	g.Use("sync")
	g.Use("time")
	pb := g.UseAs("google.golang.org/protobuf/proto", "proto")

	g.L("// 本文件由 prism 生成（每次覆盖）：单例生命周期 + 与业务无关的读写。")
	g.L("//")
	g.L("// 业务只使用 cache.Set / cache.Get / cache.GetOrSet；")
	g.L("// 键写在 key.go，类型写在 cmodel.go。")
	g.L("")
	g.L("// Config 由 gen/boot 按契约 [cache] 装配。")
	g.L("type Config struct {")
	g.L("\tShards     int")
	g.L("\tTTL        time.Duration")
	g.L("\tMaxEntries int")
	g.L("}")
	g.L("")
	g.L("var (")
	g.L("\tmu    sync.RWMutex")
	g.L("\tstore *%s.Store", pkgcache)
	g.L(")")
	g.L("")
	g.L("// Init 创建缓存单例（幂等）。")
	g.L("func Init(cfg Config) {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif store != nil {")
	g.L("\t\treturn")
	g.L("\t}")
	g.L("\topts := make([]%s.Option, 0, 3)", pkgcache)
	g.L("\tif cfg.Shards > 0 {")
	g.L("\t\topts = append(opts, %s.WithShards(cfg.Shards))", pkgcache)
	g.L("\t}")
	g.L("\tif cfg.TTL > 0 {")
	g.L("\t\topts = append(opts, %s.WithTTL(cfg.TTL))", pkgcache)
	g.L("\t}")
	g.L("\tif cfg.MaxEntries > 0 {")
	g.L("\t\topts = append(opts, %s.WithMaxEntries(cfg.MaxEntries))", pkgcache)
	g.L("\t}")
	g.L("\tstore = %s.New(opts...)", pkgcache)
	g.L("}")
	g.L("")
	g.L("// Close 释放缓存（幂等）。")
	g.L("func Close() error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif store == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\terr := store.Close()")
	g.L("\tstore = nil")
	g.L("\treturn err")
	g.L("}")
	g.L("")
	g.L("// Store 返回底层缓存（需要更底层能力时的逃生口）。")
	g.L("func Store() *%s.Store {", pkgcache)
	g.L("\tmu.RLock()")
	g.L("\tdefer mu.RUnlock()")
	g.L("\treturn store")
	g.L("}")
	g.L("")
	g.L("// ErrNotFound 表示键不存在。")
	g.L("var ErrNotFound = errors.New(\"cache: not found\")")
	g.L("")
	g.L("// Codec 选择序列化格式。")
	g.L("type Codec int")
	g.L("")
	g.L("const (")
	g.L("\t// Auto 按类型判断：proto.Message 用 proto，其余 JSON。")
	g.L("\tAuto Codec = iota")
	g.L("\t// JSON 强制 JSON。")
	g.L("\tJSON")
	g.L("\t// Proto 强制 protobuf。")
	g.L("\tProto")
	g.L(")")
	g.L("")
	g.L("type options struct {")
	g.L("\tttl   time.Duration")
	g.L("\tcodec Codec")
	g.L("}")
	g.L("")
	g.L("// Option 调整单次读写。")
	g.L("type Option func(*options)")
	g.L("")
	g.L("// WithTTL 设置过期时间。")
	g.L("func WithTTL(d time.Duration) Option { return func(o *options) { o.ttl = d } }")
	g.L("")
	g.L("// WithCodec 强制序列化格式。")
	g.L("func WithCodec(c Codec) Option { return func(o *options) { o.codec = c } }")
	g.L("")
	g.L("// Set 写入一条缓存；返回值表示是否成功写入。")
	g.L("func Set[T any](key string, v T, opts ...Option) bool {")
	g.L("\ts := Store()")
	g.L("\tif s == nil {")
	g.L("\t\treturn false")
	g.L("\t}")
	g.L("\tvar o options")
	g.L("\tfor _, fn := range opts {")
	g.L("\t\tfn(&o)")
	g.L("\t}")
	g.L("\traw, err := encode(v, o.codec)")
	g.L("\tif err != nil {")
	g.L("\t\treturn false")
	g.L("\t}")
	g.L("\tif o.ttl > 0 {")
	g.L("\t\treturn s.SetTTL(key, raw, o.ttl)")
	g.L("\t}")
	g.L("\treturn s.Set(key, raw)")
	g.L("}")
	g.L("")
	g.L("// Get 读取并反序列化；键不存在返回 ErrNotFound。")
	g.L("func Get[T any](key string, opts ...Option) (T, error) {")
	g.L("\tvar zero T")
	g.L("\ts := Store()")
	g.L("\tif s == nil {")
	g.L("\t\treturn zero, ErrNotFound")
	g.L("\t}")
	g.L("\traw, ok := s.Get(key)")
	g.L("\tif !ok {")
	g.L("\t\treturn zero, ErrNotFound")
	g.L("\t}")
	g.L("\tvar o options")
	g.L("\tfor _, fn := range opts {")
	g.L("\t\tfn(&o)")
	g.L("\t}")
	g.L("\tout, err := decode[T](raw, o.codec)")
	g.L("\tif err != nil {")
	g.L("\t\treturn zero, err")
	g.L("\t}")
	g.L("\treturn out, nil")
	g.L("}")
	g.L("")
	g.L("// GetOrSet 读穿：未命中时调用 load 并回填。")
	g.L("func GetOrSet[T any](key string, load func() (T, error), opts ...Option) (T, error) {")
	g.L("\tif v, err := Get[T](key, opts...); err == nil {")
	g.L("\t\treturn v, nil")
	g.L("\t}")
	g.L("\tv, err := load()")
	g.L("\tif err != nil {")
	g.L("\t\treturn v, err")
	g.L("\t}")
	g.L("\tSet(key, v, opts...)")
	g.L("\treturn v, nil")
	g.L("}")
	g.L("")
	g.L("// Delete 删除键。")
	g.L("func Delete(key string) {")
	g.L("\tif s := Store(); s != nil {")
	g.L("\t\ts.Delete(key)")
	g.L("\t}")
	g.L("}")
	g.L("")
	g.L("// Has 报告键是否存在。")
	g.L("func Has(key string) bool {")
	g.L("\ts := Store()")
	g.L("\tif s == nil {")
	g.L("\t\treturn false")
	g.L("\t}")
	g.L("\treturn s.Has(key)")
	g.L("}")
	g.L("")
	g.L("// encode 按 codec 编码。")
	g.L("func encode(v any, c Codec) ([]byte, error) {")
	g.L("\tif c == Auto {")
	g.L("\t\tif _, ok := v.(%s.Message); ok {", pb)
	g.L("\t\t\tc = Proto")
	g.L("\t\t} else {")
	g.L("\t\t\tc = JSON")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\tif c == Proto {")
	g.L("\t\tm, ok := v.(%s.Message)", pb)
	g.L("\t\tif !ok {")
	g.L("\t\t\treturn nil, errors.New(\"cache: proto codec needs proto.Message\")")
	g.L("\t\t}")
	g.L("\t\treturn %s.Marshal(m)", pb)
	g.L("\t}")
	g.L("\treturn json.Marshal(v)")
	g.L("}")
	g.L("")
	g.L("// decode 按 codec 解码；T 为指针类型时自动分配。")
	g.L("func decode[T any](raw []byte, c Codec) (T, error) {")
	g.L("\tvar out T")
	g.L("\tif c == Auto {")
	g.L("\t\tif isProto[T]() {")
	g.L("\t\t\tc = Proto")
	g.L("\t\t} else {")
	g.L("\t\t\tc = JSON")
	g.L("\t\t}")
	g.L("\t}")
	g.L("\tif c == Proto {")
	g.L("\t\tm, err := newProto(&out)")
	g.L("\t\tif err != nil {")
	g.L("\t\t\treturn out, err")
	g.L("\t\t}")
	g.L("\t\tif err := %s.Unmarshal(raw, m); err != nil {", pb)
	g.L("\t\t\treturn out, err")
	g.L("\t\t}")
	g.L("\t\treturn out, nil")
	g.L("\t}")
	g.L("\tif err := json.Unmarshal(raw, &out); err != nil {")
	g.L("\t\treturn out, err")
	g.L("\t}")
	g.L("\treturn out, nil")
	g.L("}")
	g.L("")
	g.L("// isProto 判断 T 是否实现 proto.Message（指针类型）。")
	g.L("func isProto[T any]() bool {")
	g.L("\tvar zero T")
	g.L("\tif _, ok := any(zero).(%s.Message); ok {", pb)
	g.L("\t\treturn true")
	g.L("\t}")
	g.L("\treturn false")
	g.L("}")
	g.L("")
	g.L("// newProto 返回 T 对应的 proto.Message；T 为 nil 指针时先分配。")
	g.L("func newProto[T any](out *T) (%s.Message, error) {", pb)
	g.L("\tif m, ok := any(*out).(%s.Message); ok && !isNil(m) {", pb)
	g.L("\t\treturn m, nil")
	g.L("\t}")
	g.L("\tv := reflect.ValueOf(out).Elem()")
	g.L("\tif v.Kind() != reflect.Ptr {")
	g.L("\t\treturn nil, errors.New(\"cache: proto codec needs a pointer type\")")
	g.L("\t}")
	g.L("\tv.Set(reflect.New(v.Type().Elem()))")
	g.L("\tm, ok := v.Interface().(%s.Message)", pb)
	g.L("\tif !ok {")
	g.L("\t\treturn nil, errors.New(\"cache: proto codec needs proto.Message\")")
	g.L("\t}")
	g.L("\treturn m, nil")
	g.L("}")
	g.L("")
	g.L("// isNil 判断接口里的指针是否为 nil。")
	g.L("func isNil(v any) bool {")
	g.L("\tif v == nil {")
	g.L("\t\treturn true")
	g.L("\t}")
	g.L("\trv := reflect.ValueOf(v)")
	g.L("\treturn rv.Kind() == reflect.Ptr && rv.IsNil()")
	g.L("}")
	return g.Bytes()
}

// emitCacheKeys 生成 cache/key.go 示例。
func emitCacheKeys(svc ir.Service) ([]byte, error) {
	g := goFileUser("cache")
	g.Use("fmt")
	g.L("// 本文件归业务所有：缓存键统一在这里定义（首次生成，之后不覆盖）。")
	g.L("")
	g.L("// 键格式约定：<域>:<标识>。")
	g.L("const keyExample = \"example:\"")
	g.L("")
	g.L("// ExampleKey 示例键构造，按业务替换。")
	g.L("func ExampleKey(id uint32) string {")
	g.L("\treturn fmt.Sprintf(\"%%s%%d\", keyExample, id)")
	g.L("}")
	return g.Bytes()
}

// emitCacheModel 生成 cache/cmodel.go 示例。
func emitCacheModel(svc ir.Service) ([]byte, error) {
	g := goFileUser("cache")
	g.Use("time")
	g.L("// 本文件归业务所有：缓存值的类型与 TTL（首次生成，之后不覆盖）。")
	g.L("")
	g.L("// Example 示例缓存类型，按业务替换。")
	g.L("type Example struct {")
	g.L("\tID     uint32    `json:\"id\"`")
	g.L("\tValue  string    `json:\"value\"`")
	g.L("\tUpdate time.Time `json:\"update\"`")
	g.L("}")
	g.L("")
	g.L("// TTLExample 示例过期时间。")
	g.L("const TTLExample = 10 * time.Minute")
	return g.Bytes()
}

// emitDBFile 生成 infra/db.go：数据库单例。
func emitDBFile(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("db")
	g.Use("fmt")
	g.Use("sync")
	pkgdb := g.UseAs("github.com/lucas-sw/prism/pkg/db", "pkgdb")
	modelPkg := ""
	if len(p.SQL[svc.Name]) > 0 {
		g.Use("context")
		modelPkg = g.Use(svc.Pkg(p.Module) + "/db/migrations")
	}

	g.L("// 本文件是服务 %s 的数据库单例：Init 一次，DB() 随处取。", svc.Name)
	g.L("")
	g.L("var (")
	g.L("\tmu       sync.RWMutex")
	g.L("\thandle   *%s.DB", pkgdb)
	g.L(")")
	g.L("")
	g.L("// Config 是数据库参数，由 gen/boot 按契约 [db] 装配。")
	g.L("type Config struct {")
	g.L("\t// DSN 是 SQLite 文件路径，如 data/%s.db。", svc.Name)
	g.L("\tDSN string")
	if modelPkg != "" {
		g.L("\t// Migrate 为真时启动即执行建表 DDL。")
		g.L("\tMigrate bool")
	}
	g.L("}")
	g.L("")
	g.L("// Init 打开数据库单例（幂等）；DSN 为空时什么都不做。")
	g.L("func Init(cfg Config) error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif handle != nil || cfg.DSN == \"\" {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\td, err := %s.Open(cfg.DSN)", pkgdb)
	g.L("\tif err != nil {")
	g.L("\t\treturn fmt.Errorf(\"fileproxy: %s: open db: %%w\", err)", svc.Name)
	g.L("\t}")
	if modelPkg != "" {
		g.L("\tif cfg.Migrate {")
		g.L("\t\tif err := d.Migrate(context.Background(), %s.Migrations()); err != nil {", modelPkg)
		g.L("\t\t\t_ = d.Close()")
		g.L("\t\t\treturn fmt.Errorf(\"fileproxy: %s: migrate: %%w\", err)", svc.Name)
		g.L("\t\t}")
		g.L("\t}")
	}
	g.L("\thandle = d")
	g.L("\treturn nil")
	g.L("}")
	g.L("")
	g.L("// DB 返回数据库单例；未 Init 时返回 nil。")
	g.L("func DB() *%s.DB {", pkgdb)
	g.L("\tmu.RLock()")
	g.L("\tdefer mu.RUnlock()")
	g.L("\treturn handle")
	g.L("}")
	g.L("")
	g.L("// Close 关闭数据库并清空单例（幂等）。")
	g.L("func Close() error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\tif handle == nil {")
	g.L("\t\treturn nil")
	g.L("\t}")
	g.L("\terr := handle.Close()")
	g.L("\thandle = nil")
	g.L("\treturn err")
	g.L("}")
	return g.Bytes()
}

// emitFileProxyFile 生成 infra/fileproxy.go：文件代理单例访问器。
func emitFileProxyFile(svc ir.Service) ([]byte, error) {
	g := goFile("fileproxy")
	g.Use("sync")
	fpPkg := g.Use("github.com/lucas-sw/prism/pkg/httpproxy")

	g.L("// 本文件是服务 %s 的文件代理单例（每次覆盖）。", svc.Name)
	g.L("")
	g.L("var (")
	g.L("\tmu     sync.RWMutex")
	g.L("\thandle *%s.Proxy", fpPkg)
	g.L(")")
	g.L("")
	g.L("// Init 由 gen/boot 在代理启动成功后注入；业务不要调用。")
	g.L("func Init(p *%s.Proxy) {", fpPkg)
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\thandle = p")
	g.L("}")
	g.L("")
	g.L("// Proxy 返回文件代理单例；未启用或未初始化时为 nil。")
	g.L("//")
	g.L("// 业务用它拼下载地址：fileproxy.Proxy().OSSURL(\"fw/app.bin\")。")
	g.L("func Proxy() *%s.Proxy {", fpPkg)
	g.L("\tmu.RLock()")
	g.L("\tdefer mu.RUnlock()")
	g.L("\treturn handle")
	g.L("}")
	g.L("")
	g.L("// Close 清空单例（幂等）。")
	g.L("func Close() error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\thandle = nil")
	g.L("\treturn nil")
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
		g.L("// SetDirectory 由 gen/boot 注入设备清单与在线判断；业务不要调用。")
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
	hf.L("// 这个类型归业务所有：prism gen 只在文件缺失时生成，之后可以自由加字段。")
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
	g := goFileUser("handler")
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
func handlerMethods(r ir.Route, kind ir.Kind, role ir.Role, id bindIdentity, hasID bool) string {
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
		// 服务端有 N 条连接，「发给谁」必须显式给，不能像客户端那样隐式用本端连接：
		// 客户端只有一条连接，服务端没有「本端连接」这个概念。
		server := role == ir.RoleServer
		// 服务端 + bind：目标参数用 bind 字段的类型与名字；
		// 否则沿用字符串 clientID。
		targetName, targetType := "clientID", "string"
		if server && hasID {
			targetName, targetType = id.Single, id.GoType
		}
		if server {
			fmt.Fprintf(&b, "// %s 是目标设备（契约 bind = %q）；跨服务调用（public）时也由调用方指定。\n", targetName, id.Field)
		}
		if r.Resp == "" {
			if server && hasID {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, %s %s, req *pb.%s) error {\n",
					r.Name, targetName, targetType, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, []%s{%s}, pb.Cmd%s, req)\n}\n\n", targetType, targetName, ir.GoIdent(r.Name))
			} else if server {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, clientID string, req *pb.%s) error {\n",
					r.Name, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, clientID, pb.Cmd%s, req)\n}\n\n", ir.GoIdent(r.Name))
			} else {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) error {\n",
					r.Name, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, pb.Cmd%s, req)\n}\n\n", ir.GoIdent(r.Name))
			}
			return b.String()
		}
		if server && hasID {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, %s %s, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, targetName, targetType, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		} else if server {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, clientID string, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		} else {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		}
		fmt.Fprintf(&b, "\tans := &pb.%s{}\n", ir.GoIdent(r.Resp))
		if server && hasID {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, []%s{%s}, pb.Cmd%s, req, ans); err != nil {\n", targetType, targetName, ir.GoIdent(r.Name))
		} else if server {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, clientID, pb.Cmd%s, req, ans); err != nil {\n", ir.GoIdent(r.Name))
		} else {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, pb.Cmd%s, req, ans); err != nil {\n", ir.GoIdent(r.Name))
		}
		fmt.Fprintf(&b, "\t\treturn nil, err\n\t}\n\treturn ans, nil\n}\n\n")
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
//
// 有 public 路由时是每次覆盖的纯生成物（带生成器头）；
// 没有时只铺一次骨架，之后归业务（不带头）。
func (e SkeletonEmitter) emitAPI(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFileUser(svc.Name)
	if len(svc.PublicRoutes()) > 0 {
		g = goFile(svc.Name)
	}
	handlerPkg := g.Use(svc.Pkg(p.Module) + "/handler")
	public := svc.PublicRoutes()
	id, idOK := identityOf(e.descFor(svc), svc)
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
		// 服务端 emit 需要显式目标：对外门面必须把目标透传下去。
		// 声明了 bind 时目标使用 bind 字段的类型，否则是字符串 clientID。
		emitServer := kind == ir.KindEmit && svc.Role == ir.RoleServer
		targetName, targetType := "clientID", "string"
		if emitServer && idOK {
			targetName, targetType = id.Single, id.GoType
		}
		// 其余（handle / emit）都返回 (ans, error)；emit 无 resp 时返回 error
		if kind == ir.KindEmit && r.Resp == "" {
			if emitServer {
				g.L("func (a *API) %s(ctx context.Context, %s %s, req *%s.%s) error {", r.Name, targetName, targetType, pb, ir.GoIdent(r.Req))
				g.L("\treturn %s.%s(ctx, %s, req)", recv, r.Name, targetName)
			} else {
				g.L("func (a *API) %s(ctx context.Context, req *%s.%s) error {", r.Name, pb, ir.GoIdent(r.Req))
				g.L("\treturn %s.%s(ctx, req)", recv, r.Name)
			}
			g.L("}")
			continue
		}
		if emitServer {
			g.L("func (a *API) %s(ctx context.Context, %s %s, req *%s.%s) (*%s.%s, error) {",
				r.Name, targetName, targetType, pb, ir.GoIdent(r.Req), pb, ir.GoIdent(r.Resp))
			g.L("\treturn %s.%s(ctx, %s, req)", recv, r.Name, targetName)
		} else {
			g.L("func (a *API) %s(ctx context.Context, req *%s.%s) (*%s.%s, error) {",
				r.Name, pb, ir.GoIdent(r.Req), pb, ir.GoIdent(r.Resp))
			g.L("\treturn %s.%s(ctx, req)", recv, r.Name)
		}
		g.L("}")
	}
	return g.Bytes()
}

// customFrameTemplate 生成自定义线格式的起步实现（CreateIfMissing）。
//
// 帧边界、头部解析、校验、加解密全部由业务在这一个文件里决定；
// 生成的 New 会把它接到 Blueprint.Wire，因此 New/Run 开箱即用。
func customFrameTemplate(p *ir.Project, svc ir.Service) (Artifact, bool) {
	rel, err := filepath.Rel(p.Root, svc.Codec.Custom)
	if err != nil || strings.HasPrefix(rel, "..") {
		return Artifact{}, false
	}
	pkg := protoStem(svc.Proto)
	// 业务自写的线格式：首次生成、之后归业务，不带头。
	g := goFileUser(pkg)
	wirePkg := g.Use("github.com/lucas-sw/prism/pkg/wire")
	g.Use("encoding/binary")
	g.Use("errors")
	g.Use("fmt")
	g.Use("hash/crc32")
	g.Use("io")

	g.L("// Package %s 是业务自写的线格式实现（契约 codec = \"custom\"）。", pkg)
	g.L("//")
	g.L("// 生成器只调用 WireCodec；帧格式完全由本文件决定。")
	g.L("// prism gen 不会覆盖本文件。")
	g.L("//")
	g.L("// 下面是「魔数 + 长度 + 命令号 + 载荷 + CRC32」的示例布局")
	g.L("// （与 DCPS 帧一致）；换成别的协议只改这两个方法。")
	g.L("")
	g.L("// 帧布局：")
	g.L("//")
	g.L("//\t+--------+--------+-----+---------+----------+")
	g.L("//\t| 0x2323 | len(2) | cmd | payload | crc32(4) |")
	g.L("//\t+--------+--------+-----+---------+----------+")
	g.L("//")
	g.L("// len 是 payload 长度；CRC32 覆盖从魔数到 payload 末尾。")
	g.L("const (")
	g.L("\theadLen = 5")
	g.L("\tcrcLen  = 4")
	g.L(")")
	g.L("")
	g.L("var head = []byte{0x23, 0x23}")
	g.L("")
	g.L("// WireCodec 返回本协议的线格式工厂。")
	g.L("//")
	g.L("// 每条连接调用一次：有状态协议（协商密钥、压缩字典）在工厂里")
	g.L("// 创建独立实例，不要共享全局变量。")
	g.L("func WireCodec() %s.CodecFactory {", wirePkg)
	g.L("\treturn func() %s.Codec { return codec{} }", wirePkg)
	g.L("}")
	g.L("")
	g.L("type codec struct{}")
	g.L("")
	g.L("// ReadFrame 从 r 里读出一整帧。")
	g.L("//")
	g.L("// TCP 下 r 是流；UDP 下 r 只包住一个数据报，两种都由 L1 保证作用域。")
	g.L("func (codec) ReadFrame(r io.Reader) (%s.Frame, error) {", wirePkg)
	g.L("\thdr := make([]byte, headLen)")
	g.L("\tif _, err := io.ReadFull(r, hdr); err != nil {")
	g.L("\t\treturn %s.Frame{}, err", wirePkg)
	g.L("\t}")
	g.L("\tif hdr[0] != head[0] || hdr[1] != head[1] {")
	g.L("\t\treturn %s.Frame{}, %s.BadFrame(errors.New(\"%s: invalid head\"))", wirePkg, wirePkg, pkg)
	g.L("\t}")
	g.L("\tn := int(binary.LittleEndian.Uint16(hdr[2:4]))")
	g.L("\ttail := make([]byte, n+crcLen)")
	g.L("\tif _, err := io.ReadFull(r, tail); err != nil {")
	g.L("\t\treturn %s.Frame{}, err", wirePkg)
	g.L("\t}")
	g.L("\tframe := make([]byte, 0, headLen+n+crcLen)")
	g.L("\tframe = append(frame, hdr...)")
	g.L("\tframe = append(frame, tail...)")
	g.L("\twant := binary.LittleEndian.Uint32(frame[headLen+n:])")
	g.L("\tif got := crc32.ChecksumIEEE(frame[:headLen+n]); got != want {")
	g.L("\t\t// 坏帧只丢这一帧，不断连接。")
	g.L("\t\treturn %s.Frame{}, %s.BadFrame(fmt.Errorf(\"%s: crc mismatch want=%%d got=%%d\", want, got))", wirePkg, wirePkg, pkg)
	g.L("\t}")
	g.L("\treturn %s.Frame{Cmd: uint32(frame[4]), Payload: frame[headLen : headLen+n]}, nil", wirePkg)
	g.L("}")
	g.L("")
	g.L("// WriteFrame 组帧（与 ReadFrame 严格对称）。")
	g.L("func (codec) WriteFrame(w io.Writer, f %s.Frame) error {", wirePkg)
	g.L("\tif len(f.Payload) > 0xFFFF {")
	g.L("\t\treturn errors.New(\"%s: payload too large\")", pkg)
	g.L("\t}")
	g.L("\tout := make([]byte, 0, headLen+len(f.Payload)+crcLen)")
	g.L("\tout = append(out, head...)")
	g.L("\tvar l [2]byte")
	g.L("\tbinary.LittleEndian.PutUint16(l[:], uint16(len(f.Payload)))")
	g.L("\tout = append(out, l[:]...)")
	g.L("\tout = append(out, byte(f.Cmd))")
	g.L("\tout = append(out, f.Payload...)")
	g.L("\tvar c [crcLen]byte")
	g.L("\tbinary.LittleEndian.PutUint32(c[:], crc32.ChecksumIEEE(out))")
	g.L("\tout = append(out, c[:]...)")
	g.L("\t_, err := w.Write(out)")
	g.L("\treturn err")
	g.L("}")
	content, err := g.Bytes()
	if err != nil {
		return Artifact{}, false
	}
	return Artifact{Path: filepath.ToSlash(rel), Content: content}, true
}

// emitReplyHelpers 生成 handler/z_pb.go：accept / reject 两个统一应答构造。
//
// 约定：契约里有一个名为 Reply 的消息，带枚举字段 result（含 accepted/rejected
// 值）和字符串字段 reason。找不到时不生成文件（不同服务可以有自己的应答形状）。
func emitReplyHelpers(p *ir.Project, svc ir.Service, desc *codec.ProtoDesc) ([]byte, string, bool) {
	if desc == nil {
		return nil, "", false
	}
	for _, m := range desc.Messages {
		if !strings.EqualFold(m.Name, "Reply") {
			continue
		}
		var enumName string
		var hasReason bool
		for _, f := range m.Fields {
			if strings.EqualFold(f.Name, "result") && f.TypeName != "" {
				if i := strings.LastIndex(f.TypeName, "."); i >= 0 {
					enumName = f.TypeName[i+1:]
				} else {
					enumName = f.TypeName
				}
			}
			if strings.EqualFold(f.Name, "reason") {
				hasReason = true
			}
		}
		if enumName == "" || !hasReason {
			return nil, "", false
		}

		g := goFile("handler")
		pb := g.Use(ProtoPkgModule(p, svc.Proto))
		g.L("// accept 构造成功应答；reason 可省略。")
		g.L("func accept(reason ...string) *%s.Reply {", pb)
		g.L("\treturn &%s.Reply{Result: %s.%s_resultAccepted, Reason: firstReason(reason)}", pb, pb, enumName)
		g.L("}")
		g.L("")
		g.L("// reject 构造失败应答；reason 可省略。")
		g.L("func reject(reason ...string) *%s.Reply {", pb)
		g.L("\treturn &%s.Reply{Result: %s.%s_resultRejected, Reason: firstReason(reason)}", pb, pb, enumName)
		g.L("}")
		g.L("")
		g.L("// firstReason 返回第一个原因（可变参数允许省略）。")
		g.L("func firstReason(reasons []string) string {")
		g.L("\tif len(reasons) > 0 {")
		g.L("\t\treturn reasons[0]")
		g.L("\t}")
		g.L("\treturn \"\"")
		g.L("}")
		b, err := g.Bytes()
		if err != nil {
			return nil, "", false
		}
		return b, "z_pb.go", true
	}
	return nil, "", false
}
