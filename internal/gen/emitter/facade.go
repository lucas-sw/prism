package emitter

import (
	"strings"

	"github.com/lucas-sw/prism/internal/gen/ir"
)

// FacadeEmitter 生成 gen/p：跨服务门面。
//
// 红线（零循环依赖）：gen/p 只声明纯接口与全局指针，
// 严禁 import services/* 或 gen/boot —— 实现由 boot 注入。
type FacadeEmitter struct{}

// Name 实现 Emitter。
func (FacadeEmitter) Name() string { return "facade" }

// Emit 实现 Emitter。
func (FacadeEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	var out []Artifact

	base, err := emitPBase()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: "gen/p/base.go", Content: base, Policy: Overwrite})

	if len(p.Facades) > 0 {
		global, err := emitPGlobal(p)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: "gen/p/global.go", Content: global, Policy: Overwrite})
	}
	return out, nil
}

// emitPBase 生成基础组件槽（Log / Cache / DB）。
func emitPBase() ([]byte, error) {
	g := goFile("p")
	g.Use("log/slog")
	g.Use("sync")

	g.L("// 基础组件槽：由 main.go 注入；未注入时使用最小可用实现。")
	g.L("var (")
	g.L("\t// Log 全局日志。")
	g.L("\tLog *slog.Logger = slog.Default()")
	g.L("\t// Cache 全局缓存；未注入时为内存实现。")
	g.L("\tCache CacheAPI = newMemCache()")
	g.L("\t// DB 全局数据层；未注入时为 noop。")
	g.L("\tDB DBAPI = noopDB{}")
	g.L(")")
	g.L("")

	g.L("// CacheAPI 是极简缓存接口，不强绑定任何第三方驱动。")
	g.L("type CacheAPI interface {")
	g.L("\tGet(key string) (string, bool)")
	g.L("\tSet(key, value string)")
	g.L("\tDelete(key string)")
	g.L("}")
	g.L("")

	g.L("// DBAPI 是极简数据层接口；默认 noop，业务可替换为 SQLite / MySQL / PG。")
	g.L("type DBAPI interface {")
	g.L("\tExec(query string, args ...any) error")
	g.L("\tQuery(query string, args ...any) (string, bool, error)")
	g.L("}")
	g.L("")

	g.L("type memCache struct {")
	g.L("\tmu sync.RWMutex")
	g.L("\tm  map[string]string")
	g.L("}")
	g.L("")
	g.L("func newMemCache() *memCache { return &memCache{m: map[string]string{}} }")
	g.L("")
	g.L("func (c *memCache) Get(k string) (string, bool) {")
	g.L("\tc.mu.RLock()")
	g.L("\tdefer c.mu.RUnlock()")
	g.L("\tv, ok := c.m[k]")
	g.L("\treturn v, ok")
	g.L("}")
	g.L("")
	g.L("func (c *memCache) Set(k, v string) {")
	g.L("\tc.mu.Lock()")
	g.L("\tdefer c.mu.Unlock()")
	g.L("\tc.m[k] = v")
	g.L("}")
	g.L("")
	g.L("func (c *memCache) Delete(k string) {")
	g.L("\tc.mu.Lock()")
	g.L("\tdefer c.mu.Unlock()")
	g.L("\tdelete(c.m, k)")
	g.L("}")
	g.L("")
	g.L("type noopDB struct{}")
	g.L("")
	g.L("func (noopDB) Exec(string, ...any) error                { return nil }")
	g.L("func (noopDB) Query(string, ...any) (string, bool, error) { return \"\", false, nil }")

	return g.Bytes()
}

// emitPGlobal 生成跨服务门面：p.<Service> 为纯接口。
func emitPGlobal(p *ir.Project) ([]byte, error) {
	g := goFile("p")

	g.L("// 跨服务门面：业务通过 p.<Service> 调用其他服务，不直接 import services/*。")
	g.L("//")
	g.L("// 本包严禁 import services/* 或 gen/boot：实现由 gen/boot 在启动时注入。")
	g.L("")
	g.L("var (")
	for _, f := range p.Facades {
		g.L("\t// %s 是服务 %s 对外暴露的能力。", ir.GoIdent(f.Service), f.Service)
		g.L("\t%s %sAPI", ir.GoIdent(f.Service), ir.GoIdent(f.Service))
	}
	g.L(")")
	g.L("")

	for _, f := range p.Facades {
		id := ir.GoIdent(f.Service)
		g.L("// %sAPI 是服务 %s 的对外接口。", id, f.Service)
		g.L("type %sAPI interface {", id)
		for _, m := range f.Methods {
			g.L("\t%s(%s) %s", m.Name, m.Params, m.Results)
		}
		g.L("}")
		g.L("")
	}
	return g.Bytes()
}

// goIdent 是 ir.GoIdent 的薄封装，便于本包内使用。
func goIdent(s string) string { return ir.GoIdent(s) }

var _ = strings.TrimSpace
