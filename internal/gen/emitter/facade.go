package emitter

import (
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/ir"
)

// FacadeEmitter 生成 app/service：跨服务门面。
//
// 红线（零循环依赖）：gen/p 只声明纯接口与全局指针，
// 严禁 import services/* 或 gen/boot —— 实现由 boot 注入。
type FacadeEmitter struct{}

// Name 实现 Emitter。
func (FacadeEmitter) Name() string { return "facade" }

// Emit 实现 Emitter。
func (FacadeEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	var out []Artifact

	base, err := emitCommon()
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: "app/common/log.go", Content: base, Policy: Overwrite})

	if len(p.Facades) > 0 {
		global, err := emitFacadeGlobal(p)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: "app/service/global.go", Content: global, Policy: Overwrite})
	}
	return out, nil
}

// emitCommon 生成 app/common：用户可见的公共设施。
//
// 只放进程级、与具体协议无关的东西（日志）；cache / db / fileproxy 是
// 服务级资源，各自在 services/<svc>/infra 下一个工具一个文件。
func emitCommon() ([]byte, error) {
	g := goFile("common")
	g.Use("log/slog")

	g.L("// Log 是进程级日志；各服务的 cache / db 由 services/<svc>/infra 装配。")
	g.L("var Log *slog.Logger = slog.Default()")
	return g.Bytes()
}

// emitFacadeGlobal 生成跨服务门面：app.<Service> 为纯接口。
func emitFacadeGlobal(p *ir.Project) ([]byte, error) {
	g := goFile("app")

	g.L("// 跨服务门面：业务通过 app.<Service> 调用其他服务，不直接 import services/*。")
	g.L("//")
	g.L("// 本包严禁 import services/* 或 gen/boot：实现由各服务 run.go 注入。")
	g.L("")

	// 方法签名来自 api.go 的 AST 扫描，可能引用 context / pb。
	// 一个工程可以有多个协议分组，所以 pb 必须按门面所属服务分别起别名。
	needCtx := false
	pbAlias := map[string]string{} // facade service → 别名
	for _, f := range p.Facades {
		if len(f.Methods) == 0 {
			continue
		}
		for _, m := range f.Methods {
			if strings.Contains(m.Params, "context.") || strings.Contains(m.Results, "context.") {
				needCtx = true
			}
		}
		if !facadeUsesPB(f) {
			continue
		}
		if svc, ok := serviceByName(p, f.Service); ok {
			group := protoGroup(svc.Proto)
			alias := "pb" + ir.GoIdent(group)
			pbAlias[f.Service] = alias
			g.UseAs(ProtoPkgModule(p, svc.Proto), alias)
		}
	}
	if needCtx {
		g.Use("context")
	}

	g.L("var (")
	for _, f := range p.Facades {
		if len(f.Methods) == 0 {
			continue
		}
		g.L("\t// %s 是服务 %s 对外暴露的能力。", ir.GoIdent(f.Service), f.Service)
		g.L("\t%s %sAPI", ir.GoIdent(f.Service), ir.GoIdent(f.Service))
	}
	g.L(")")
	g.L("")

	for _, f := range p.Facades {
		if len(f.Methods) == 0 {
			continue
		}
		id := ir.GoIdent(f.Service)
		g.L("// %sAPI 是服务 %s 的对外接口。", id, f.Service)
		g.L("type %sAPI interface {", id)
		alias := pbAlias[f.Service]
		for _, m := range f.Methods {
			params, results := m.Params, m.Results
			if alias != "" && alias != "pb" {
				params = strings.ReplaceAll(params, "pb.", alias+".")
				results = strings.ReplaceAll(results, "pb.", alias+".")
			}
			// 多返回值必须加括号：renderFields 产出 "string, bool"，
			// 直接拼进接口会变成 "M() string, bool" 而语法非法。
			if strings.Contains(results, ",") {
				results = "(" + results + ")"
			}
			g.L("\t%s(%s) %s", m.Name, params, results)
		}
		g.L("}")
		g.L("")
	}
	return g.Bytes()
}

// goIdent 是 ir.GoIdent 的薄封装，便于本包内使用。
func goIdent(s string) string { return ir.GoIdent(s) }

var _ = strings.TrimSpace

// protoGroup 返回协议文件的分组名（目录名或文件 stem）。
func protoGroup(protoPath string) string {
	stem := strings.TrimSuffix(filepath.Base(protoPath), filepath.Ext(protoPath))
	return stem
}

// serviceByName 按名字查服务。
func serviceByName(p *ir.Project, name string) (ir.Service, bool) {
	for _, svc := range p.Services {
		if svc.Name == name {
			return svc, true
		}
	}
	return ir.Service{}, false
}

// facadeUsesPB 报告门面方法是否引用 pb 类型。
func facadeUsesPB(f ir.Facade) bool {
	for _, m := range f.Methods {
		if strings.Contains(m.Params, "pb.") || strings.Contains(m.Results, "pb.") {
			return true
		}
	}
	return false
}
