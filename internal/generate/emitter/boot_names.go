package emitter

import (
	"strings"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

func dbDSN(svc ir.Service) string {
	if svc.DB.Enabled && svc.DB.DSN != "" {
		return svc.DB.DSN
	}
	return "data/" + svc.Name + ".db"
}

// clientID 给 client 服务一个默认身份。
func clientID(svc ir.Service) string {
	if svc.Role == ir.RoleClient {
		return svc.Name + "-001"
	}
	return ""
}

// bootAlias 返回 internal/boot/<svc> 的 import 别名。
func bootAlias(name string) string {
	return "svc" + ir.GoIdent(name)
}

// facadeAlias 返回 services/<svc> 的 import 别名；name 为空时返回门面包的别名。
func facadeAlias(name string) string {
	if name == "" {
		return "facade"
	}
	return "svcapi" + ir.GoIdent(name)
}

// stringFields 返回消息里的 string 字段名（用于给示例任务填内容）。
func stringFields(desc *codec.ProtoDesc, msg string) []string {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[msg]
	if !ok {
		return nil
	}
	var out []string
	for _, f := range m.Fields {
		if f.Type == "STRING" && !f.Repeated {
			out = append(out, f.Name)
		}
	}
	return out
}

// descriptiveField 判断字段是否适合放演示用的时间戳。
//
// 只给描述性字段填内容；id / secret / code 这类身份或键值字段保持零值，
// 否则 bind 字段会被写成 "ping@HH:MM:SS"，服务端注册的身份就是脏的。
func descriptiveField(name string) bool {
	switch strings.ToLower(name) {
	case "msg", "message", "text", "content", "reason", "desc", "description":
		return true
	}
	return false
}

// serviceHasPublic 报告该服务是否声明了 public 路由。
func serviceHasPublic(p *ir.Project, svcName string) bool {
	for _, svc := range p.Services {
		if svc.Name == svcName {
			return len(svc.PublicRoutes()) > 0
		}
	}
	return false
}

// facadeOf 返回该服务的门面名；出现在门面表里就需要注入。
//
// 门面表来自 api.go 的 AST 扫描：public 路由会生成方法，
// 业务手写的 api.go 方法同样算。
func facadeOf(p *ir.Project, svcName string) string {
	for _, f := range p.Facades {
		if f.Service == svcName {
			return f.Service
		}
	}
	return ""
}
