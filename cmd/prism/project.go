// Package main 实现 prism CLI：目录即服务的多服务编排器。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/internal/gen"
)

// Project 是整个工程的中间表示（ProjectIR）。
type Project struct {
	// ConfigsMode 为 true 表示输入来自 configs/ 契约。
	// 此模式下运行期配置直接取自契约，不再生成根目录 prism.toml。
	ConfigsMode bool
	Root        string
	Module      string
	Config      PrismConfig
	Protos      []Proto
	Services    []Service
}

// PrismConfig 对应工程根目录的 prism.toml（运行期配置）。
type PrismConfig struct {
	Log      LogConfig                `toml:"log"`
	Services map[string]ServiceConfig `toml:"services"`
}

// LogConfig 是全局日志配置。
type LogConfig struct {
	Level string `toml:"level"`
}

// ServiceConfig 是单个服务的运行期配置。
type ServiceConfig struct {
	Proto       string `toml:"proto"`
	Role        string `toml:"role"` // 派生实例可覆盖基础协议角色（如基础 server、派生 client）
	Listen      string `toml:"listen"`
	Dial        string `toml:"dial"`
	ClientID    string `toml:"client_id"`
	Reconnect   string `toml:"reconnect"`
	Timeout     int    `toml:"timeout"`
	Cache       string `toml:"cache"`
	CacheMax    int    `toml:"cache_max"`
	CacheShards int    `toml:"cache_shards"`
}

// AppName 返回本工程的 app 名（一个二进制只装配一个 app）。
//
// 取按名称排序后的第一个服务；空工程返回空串。
func (p *Project) AppName() string {
	svcs := sortedServices(p)
	if len(svcs) == 0 {
		return ""
	}
	return svcs[0].Name
}

// Proto 是一个协议目录（apps/<name>/proto）。
type Proto struct {
	Name      string
	AppDir    string
	ProtoDir  string
	ProtoFile string
	TOMLFile  string
	Role      string
	// Addr 是契约 [service].addr，用于首次写入根 prism.toml 的运行期监听地址。
	Addr    string
	Cache   bool
	PkgName string // 生成包名，如 ceispb
	// Transport 是 [transport] 段（configs 模式下由 CLI 解析）。
	Transport transportSpec
	// Route 是交给生成器的协议级声明（configs 模式下由契约合并而成）。
	// 进程内直接传入，不再落任何中间 TOML。
	Route *gen.Route
}

// Service 是运行期服务实例（可与 Proto 一对一，也可同协议派生多实例）。
type Service struct {
	Name   string // 服务名，如 ceis 或 ogcp_backup
	Proto  string // 关联协议所属服务名
	AppDir string
	Role   string
	// Addr 来自协议契约 [service].addr；为空时按角色使用默认地址。
	Addr  string
	Cache bool
	// SeparateGlue 表示派生实例与基础协议角色相反，需要在自己的
	// apps/<name>/proto 下生成角色专属胶水包（引用基础协议消息）。
	SeparateGlue bool
	// RouteTOML 是本 app 专属的命令表（configs 模式下由 configs/*.toml 生成）。
	// 为空时回退到协议目录下的 <proto>.toml。
	RouteTOML string
}

// ProtoRef 是服务使用的协议胶水包信息。
type ProtoRef struct {
	PkgName    string // 生成包名，如 ceispb / iotedgepb
	ImportPath string // 完整 import 路径
	Dir        string // 相对工程根目录，如 apps/ceis/proto
	// 双端协议（server/client 分子包）时，消息包与本包不同：
	MsgImport string // 消息包的 import 路径
	MsgPkg    string // 消息包的包名
}

// ProtoRefOf 返回服务对应的协议胶水包。
func (p *Project) ProtoRefOf(s Service) ProtoRef {
	if s.SeparateGlue {
		dir := "apps/" + s.Name + "/proto"
		return ProtoRef{PkgName: protoPkg(s.Name), ImportPath: p.Module + "/" + dir, Dir: dir}
	}
	spec, ok := p.ProtoByName(s.Proto)
	if ok && spec.ProtoDir != "" {
		// 协议产物目录由 Proto 决定：config 模式为 protocol/<proto>，
		// 旧布局为 apps/<proto>/proto。
		dir := filepath.ToSlash(spec.ProtoDir)
		if rel, err := filepath.Rel(p.Root, spec.ProtoDir); err == nil {
			dir = filepath.ToSlash(rel)
		}
		// 双端协议：胶水按 role 落在子包 server/ client/，
		// 服务句柄类型（ServerService / ClientService）也在子包里。
		if p.ProtoIsMultiRole(s.Proto) {
			sub := dir + "/" + s.Role
			return ProtoRef{
				PkgName:    spec.PkgName + s.Role,
				ImportPath: p.Module + "/" + sub,
				Dir:        sub,
				MsgImport:  p.Module + "/" + dir,
				MsgPkg:     spec.PkgName,
			}
		}
		return ProtoRef{PkgName: spec.PkgName, ImportPath: p.Module + "/" + dir, Dir: dir}
	}
	return ProtoRef{PkgName: spec.PkgName, ImportPath: p.Module + "/apps/" + s.Proto + "/proto", Dir: "apps/" + s.Proto + "/proto"}
}

// GoName 返回服务名对应的 Go 导出名，如 ogcp_backup -> OgcpBackup。
func (s Service) GoName() string { return goExported(s.Name) }

// SvcVar 返回 p 层全局变量名，如 SvcCeis。
func (s Service) SvcVar() string { return "Svc" + goExported(s.Name) }

// HandleType 返回 p 层句柄类型名，如 CeisHandle。
func (s Service) HandleType() string { return goExported(s.Name) + "Handle" }

// ProtoByName 查找协议。
func (p *Project) ProtoByName(name string) (Proto, bool) {
	for _, pr := range p.Protos {
		if pr.Name == name {
			return pr, true
		}
	}
	return Proto{}, false
}

// readModule 从 go.mod 读取模块路径。
func readModule(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("read go.mod: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", errors.New("go.mod: module directive not found")
}

// sortedServices 返回按名称排序的服务。
func sortedServices(proj *Project) []Service {
	out := append([]Service(nil), proj.Services...)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// hasCache 报告是否存在启用缓存的服务。
func hasCache(proj *Project) bool {
	for _, s := range proj.Services {
		if s.Cache {
			return true
		}
	}
	return false
}

// ProtoIsMultiRole 判断某协议是否同时存在 server 与 client 两端。
func (p *Project) ProtoIsMultiRole(protoName string) bool {
	seen := map[string]bool{}
	for _, s := range p.Services {
		if s.Proto == protoName && !s.SeparateGlue {
			seen[s.Role] = true
		}
	}
	return seen["server"] && seen["client"]
}
