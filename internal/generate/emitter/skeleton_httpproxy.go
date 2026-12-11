package emitter

// 本文件生成 services/<svc>/httpproxy 的访问器。

import "github.com/lucas-sw/prism/internal/generate/ir"

func emitHTTPProxyFile(svc ir.Service) ([]byte, error) {
	g := goFile("httpproxy")
	g.Use("net/url")
	g.Use("strings")
	g.Use("sync")
	fpPkg := g.Use("github.com/lucas-sw/prism/pkg/httpproxy")

	g.L("// 本文件是服务 %s 的边缘文件代理单例（每次覆盖）。", svc.Name)
	g.L("")
	g.L("var (")
	g.L("\tmu      sync.RWMutex")
	g.L("\thandle  *%s.Proxy", fpPkg)
	g.L("\tselfURL string")
	g.L(")")
	g.L("")
	g.L("// Init 由 app/boot 在代理启动成功后注入；业务不要调用。")
	g.L("func Init(p *%s.Proxy, baseURL string) {", fpPkg)
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\thandle = p")
	g.L("\tselfURL = strings.TrimRight(baseURL, \"/\")")
	g.L("}")
	g.L("")
	g.L("// Proxy 返回代理单例；未启用或未初始化时为 nil。")
	g.L("func Proxy() *%s.Proxy {", fpPkg)
	g.L("\tmu.RLock()")
	g.L("\tdefer mu.RUnlock()")
	g.L("\treturn handle")
	g.L("}")
	g.L("")
	g.L("// URL 拼出 /f/<key> 下载地址；未初始化时返回空串。")
	g.L("func URL(key string) string {")
	g.L("\tmu.RLock()")
	g.L("\tdefer mu.RUnlock()")
	g.L("\tif selfURL == \"\" {")
	g.L("\t\treturn \"\"")
	g.L("\t}")
	g.L("\treturn selfURL + \"/f/\" + url.PathEscape(strings.TrimLeft(key, \"/\"))")
	g.L("}")
	g.L("")
	g.L("// Close 清空单例（幂等）。")
	g.L("func Close() error {")
	g.L("\tmu.Lock()")
	g.L("\tdefer mu.Unlock()")
	g.L("\thandle = nil")
	g.L("\tselfURL = \"\"")
	g.L("\treturn nil")
	g.L("}")
	return g.Bytes()
}

// emitSession 生成 services/<svc>/z_session.go：出站会话。
//
// Session 由 handler 持有，入站请求与周期任务共用同一份实现：
// 发送时从 ctx 里取「本次请求的来源连接」，取不到就回落到本端连接。
