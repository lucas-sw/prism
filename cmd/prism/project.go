// Package main 实现 prism CLI：目录即服务的多服务编排器。
package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// Project 是整个工程的中间表示（ProjectIR）。
type Project struct {
	Root     string
	Module   string
	Config   PrismConfig
	Protos   []Proto
	Services []Service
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
	Proto       string `toml:"proto"`        // 派生实例时指向已有协议所属服务
	Listen      string `toml:"listen"`       // server 角色监听地址
	Dial        string `toml:"dial"`         // client 角色拨号地址
	ClientID    string `toml:"client_id"`    // client 角色身份
	Reconnect   string `toml:"reconnect"`    // client 角色重连间隔
	Timeout     int    `toml:"timeout"`      // 单次请求超时（秒）
	Cache       string `toml:"cache"`        // 缓存默认 TTL，留空表示不启用
	CacheMax    int    `toml:"cache_max"`    // 缓存条数上限
	CacheShards int    `toml:"cache_shards"` // 缓存分片数
}

// Proto 是一个协议目录（apps/<name>/proto）。
type Proto struct {
	Name      string // 所属服务名，如 ceis
	AppDir    string // apps/ceis
	ProtoDir  string // apps/ceis/proto
	ProtoFile string // apps/ceis/proto/ceis.proto
	TOMLFile  string // apps/ceis/proto/ceis.toml
	Role      string // server | client
	Cache     bool   // 协议声明是否启用缓存
	PkgName   string // 生成包名，如 ceispb
}

// Service 是运行期服务实例（可与 Proto 一对一，也可同协议派生多实例）。
type Service struct {
	Name   string // 服务名，如 ceis 或 ogcp_backup
	Proto  string // 关联协议所属服务名
	AppDir string // apps/<name>
	Role   string // server | client
	Cache  bool   // 是否启用缓存
}

// GoName 返回服务名对应的 Go 导出名，如 ogcp_backup -> OgcpBackup。
func (s Service) GoName() string { return goExported(s.Name) }

// SvcVar 返回 p 层全局变量名，如 SvcCeis。
func (s Service) SvcVar() string { return "Svc" + goExported(s.Name) }

// HandleType 返回 p 层句柄类型名，如 CeisHandle。
func (s Service) HandleType() string { return goExported(s.Name) + "Handle" }

// APIType 返回跨服业务接口名，如 CeisAPI。
func (s Service) APIType() string { return goExported(s.Name) + "API" }

// ProtoByName 查找协议。
func (p *Project) ProtoByName(name string) (Proto, bool) {
	for _, pr := range p.Protos {
		if pr.Name == name {
			return pr, true
		}
	}
	return Proto{}, false
}

// goExported 把 snake_case / kebab-case 转为 PascalCase。
func goExported(s string) string {
	parts := strings.FieldsFunc(s, func(r rune) bool { return r == '_' || r == '-' || r == '.' })
	var b strings.Builder
	for _, part := range parts {
		if part == "" {
			continue
		}
		b.WriteString(strings.ToUpper(part[:1]))
		b.WriteString(part[1:])
	}
	return b.String()
}

// protoPkg 返回协议生成包名，如 ceis -> ceispb。
func protoPkg(name string) string { return strings.ToLower(name) + "pb" }

// Discover 解析整个工程，构建 ProjectIR。
func Discover(root string) (*Project, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return nil, err
	}
	proj := &Project{Root: abs}

	module, err := readModule(abs)
	if err != nil {
		return nil, err
	}
	proj.Module = module

	cfgPath := filepath.Join(abs, "prism.toml")
	if data, err := os.ReadFile(cfgPath); err == nil {
		if _, err := toml.Decode(string(data), &proj.Config); err != nil {
			return nil, fmt.Errorf("prism.toml: %w", err)
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}

	protos, err := scanProtos(abs)
	if err != nil {
		return nil, err
	}
	proj.Protos = protos
	proj.Services = deriveServices(proj.Config, protos)
	return proj, nil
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

// scanProtos 扫描 apps/<name>/proto/<name>.proto。
func scanProtos(root string) ([]Proto, error) {
	base := filepath.Join(root, "apps")
	entries, err := os.ReadDir(base)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var out []Proto
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		appDir := filepath.Join(base, name)
		protoDir := filepath.Join(appDir, "proto")
		protoFile := filepath.Join(protoDir, name+".proto")
		if _, err := os.Stat(protoFile); err != nil {
			continue // 派生实例没有自己的 proto/
		}
		pr := Proto{
			Name: name, AppDir: appDir, ProtoDir: protoDir,
			ProtoFile: protoFile, TOMLFile: filepath.Join(protoDir, name+".toml"),
			PkgName: protoPkg(name),
		}
		if f, err := os.Open(pr.TOMLFile); err == nil {
			var rt routeMeta
			if _, err := toml.NewDecoder(f).Decode(&rt); err == nil {
				pr.Role = rt.Service.Role
				pr.Cache = rt.Cache.Enabled
			}
			_ = f.Close()
		}
		if pr.Role == "" {
			pr.Role = defaultRole
		}
		out = append(out, pr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// routeMeta 只读取协议 TOML 的少数字段。
type routeMeta struct {
	Service struct {
		Role string `toml:"role"`
	} `toml:"service"`
	Cache struct {
		Enabled bool `toml:"enabled"`
	} `toml:"cache"`
}

// deriveServices 由协议目录与 [services.<alias>] 派生服务列表。
func deriveServices(cfg PrismConfig, protos []Proto) []Service {
	byProto := map[string]Proto{}
	for _, p := range protos {
		byProto[p.Name] = p
	}

	var out []Service
	seen := map[string]bool{}
	claim := func(name, proto string) {
		if seen[name] {
			return
		}
		pr, ok := byProto[proto]
		if !ok {
			return
		}
		seen[name] = true
		out = append(out, Service{
			Name: name, Proto: proto,
			AppDir: filepath.Join("apps", name),
			Role:   pr.Role, Cache: pr.Cache,
		})
	}

	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		proto := cfg.Services[name].Proto
		if proto == "" {
			proto = name
		}
		claim(name, proto)
	}
	for _, p := range protos {
		claim(p.Name, p.Name)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// defaultRole 在协议 TOML 缺失时使用。
const defaultRole = "server"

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
