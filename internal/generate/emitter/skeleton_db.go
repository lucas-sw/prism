package emitter

// 本文件生成 services/<svc>/db 的单例。

import "github.com/lucas-sw/prism/internal/generate/ir"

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
	g.L("// Config 是数据库参数，由 app/boot 按契约 [db] 装配。")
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
	g.L("\t\treturn fmt.Errorf(\"db: %s: open db: %%w\", err)", svc.Name)
	g.L("\t}")
	if modelPkg != "" {
		g.L("\tif cfg.Migrate {")
		g.L("\t\tif err := d.Migrate(context.Background(), %s.Migrations()); err != nil {", modelPkg)
		g.L("\t\t\t_ = d.Close()")
		g.L("\t\t\treturn fmt.Errorf(\"db: %s: migrate: %%w\", err)", svc.Name)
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

// emitHTTPProxyFile 生成 services/<svc>/httpproxy/httpproxy.go：代理单例访问器。
