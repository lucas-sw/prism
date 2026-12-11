package emitter

import (
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件生成服务骨架里的可选工具包：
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
//	httpproxy/httpproxy.go  代理单例访问器（覆盖）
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
	if svc.HTTPProxy.Enabled {
		f, err := emitHTTPProxyFile(svc)
		if err != nil {
			return nil, err
		}
		out = append(out, Artifact{Path: "services/" + svc.Name + "/httpproxy/httpproxy.go", Content: f, Policy: Overwrite})
	}
	return out, nil
}
