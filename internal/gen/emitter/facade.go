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

// emitPBase 生成 gen/p 的基础组件槽。
//
// 只保留进程级日志：cache 与 db 是服务级资源，由每个服务在自己的
// gen/boot/<svc> 里装配，生成器不再在 gen/p 里伪造内存实现。
func emitPBase() ([]byte, error) {
	g := goFile("p")
	g.Use("log/slog")

	g.L("// Log 是进程级日志；各服务的 cache / db 由 gen/boot/<svc> 独立装配。")
	g.L("var Log *slog.Logger = slog.Default()")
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
			// 多返回值必须加括号：renderFields 产出 "string, bool"，
			// 直接拼进接口会变成 "M() string, bool" 而语法非法。
			res := m.Results
			if strings.Contains(res, ",") {
				res = "(" + res + ")"
			}
			g.L("\t%s(%s) %s", m.Name, m.Params, res)
		}
		g.L("}")
		g.L("")
	}
	return g.Bytes()
}

// goIdent 是 ir.GoIdent 的薄封装，便于本包内使用。
func goIdent(s string) string { return ir.GoIdent(s) }

var _ = strings.TrimSpace
