package emitter

// 本文件生成 public 门面 api.go。

import "github.com/lucas-sw/prism/internal/generate/ir"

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
