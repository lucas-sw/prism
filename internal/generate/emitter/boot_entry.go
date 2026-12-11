package emitter

import "github.com/lucas-sw/prism/internal/generate/ir"

func emitBootEntry(p *ir.Project) ([]byte, error) {
	g := goFile("boot")
	g.Use("context")
	g.Use("log/slog")
	g.Use("os")
	g.UseAs("github.com/lucas-sw/prism/pkg/launcher", "launcher")
	for _, svc := range sortedService(p) {
		g.UseAs(p.Module+"/internal/boot/"+svc.Name, bootAlias(svc.Name))
	}
	// 门面注入分两路：
	//   - 声明了 public 路由的服务：由它自己的 run.go 用 handler 实例注入；
	//   - 其余（手写 api.go）：在这里注入 NewAPI(nil)，维持原有行为。
	var handFacades []ir.Facade
	for _, f := range p.Facades {
		if len(f.Methods) > 0 && !serviceHasPublic(p, f.Service) {
			handFacades = append(handFacades, f)
		}
	}
	facadePkg := ""
	if len(handFacades) > 0 {
		facadePkg = g.UseAs(p.Module+"/app", facadeAlias(""))
		for _, f := range handFacades {
			g.UseAs(p.Module+"/services/"+f.Service, facadeAlias(f.Service))
		}
	}

	g.L("// RegisterAll 注入手写门面并注册全部服务。")
	g.L("//")
	g.L("// 顺序不在这里决定：pkg/launcher 按 order → 角色（server 先）→ 名字排序，")
	g.L("// 并在 server 就绪（Ready 关闭）后才拉起下一个服务。")
	g.L("func RegisterAll() {")
	if len(handFacades) > 0 {
		g.L("\t// 手写门面：服务启动前注入，保证 app.<Service> 可解析。")
		g.L("\t// 参数个数按 api.go 里 NewAPI 的实际签名生成，不再盲注 nil。")
		for _, f := range handFacades {
			switch f.NewAPIArgs {
			case 0:
				g.L("\t%s.%s = %s.NewAPI()", facadePkg, ir.GoIdent(f.Service), facadeAlias(f.Service))
			case 1:
				g.L("\t%s.%s = %s.NewAPI(nil)", facadePkg, ir.GoIdent(f.Service), facadeAlias(f.Service))
			default:
				// 签名未知或参数多于 1 个：交给业务自己在 main 里注入。
			}
		}
		g.L("")
	}
	for _, svc := range sortedService(p) {
		g.L("\tlauncher.Register(launcher.Spec{")
		g.L("\t\tName: %s, Role: %s, Order: %d,", quote(svc.Name), quote(string(svc.Role)), svc.Order)
		g.L("\t\tRun: %s.Run, Ready: %s.Ready(),", bootAlias(svc.Name), bootAlias(svc.Name))
		g.L("\t})")
	}
	g.L("}")
	g.L("")
	g.L("// Run 拉起注册的服务：默认全部，可用 -services=a,b 或 PRISM_SERVICES 只起一部分。")
	g.L("func Run(ctx context.Context, logger *slog.Logger) error {")
	g.L("\tRegisterAll()")
	g.L("\treturn launcher.Run(ctx, logger, launcher.Only(launcher.ServicesFromArgs(os.Args[1:])...))")
	g.L("}")
	g.L("")
	g.L("// MustRun 是 main 的极简入口：失败直接退出。")
	g.L("func MustRun(ctx context.Context) {")
	g.L("\tlogger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))")
	g.L("\tif err := Run(ctx, logger); err != nil {")
	g.L("\t\tlogger.Error(\"service failed\", \"err\", err)")
	g.L("\t\tos.Exit(1)")
	g.L("\t}")
	g.L("}")

	return g.Bytes()
}

// dbDSN 返回本服务的数据库文件路径。
