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
	Proto       string `toml:"proto"`     // 派生实例时指向已有协议目录
	Listen      string `toml:"listen"`    // server 角色监听地址
	Dial        string `toml:"dial"`      // client 角色拨号地址
	ClientID    string `toml:"client_id"` // client 角色身份
	Reconnect   string `toml:"reconnect"` // client 角色重连间隔
	Timeout     int    `toml:"timeout"`   // 单次请求超时（秒）
	Cache       string `toml:"cache"`     // 缓存默认 TTL，留空表示不启用
	CacheMax    int    `toml:"cache_max"` // 缓存条数上限
	CacheShards int    `toml:"cache_shards"`
}

// Proto 是一个协议目录。
type Proto struct {
	Name      string // 目录名，如 ceis
	Dir       string // proto/ceis
	ProtoFile string // proto/ceis/ceis.proto
	TOMLFile  string // proto/ceis/ceis.toml
	Role      string // server | client
	Cache     bool   // 协议声明是否启用缓存
	PkgName   string // protobuf package，如 ceis
	APIPkg    string // 生成的 api 包名，如 ceisapi
}

// Service 是运行期服务实例（可与 Proto 一对一，也可同协议派生多实例）。
type Service struct {
	Name  string // 服务名，如 ceis 或 ogcp_backup
	Proto string // 关联的协议目录名
	Role  string // server | client
	Cache bool   // 是否启用缓存
}

// GoName 返回服务名对应的 Go 导出名，如 ogcp_backup -> OGCPBackup。
func (s Service) GoName() string { return goExported(s.Name) }

// SvcVar 返回 p 层全局变量名，如 SvcCEIS。
func (s Service) SvcVar() string { return "Svc" + goExported(s.Name) }

// HandleType 返回 p 层句柄类型名，如 CEISHandle。
func (s Service) HandleType() string { return goExported(s.Name) + "Handle" }

// APIType 返回跨服业务接口名，如 CEISAPI。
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

// apiPkg 返回协议对应的 api 包名。
func apiPkg(protoName string) string { return strings.ToLower(protoName) + "api" }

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

// scanProtos 扫描 proto/<name>/ 目录。
func scanProtos(root string) ([]Proto, error) {
	base := filepath.Join(root, "proto")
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
		dir := filepath.Join(base, name)
		protoFile := filepath.Join(dir, name+".proto")
		tomlFile := filepath.Join(dir, name+".toml")
		if _, err := os.Stat(protoFile); err != nil {
			continue
		}
		pr := Proto{
			Name: name, Dir: dir, ProtoFile: protoFile, TOMLFile: tomlFile,
			PkgName: name, APIPkg: apiPkg(name),
		}
		if f, err := os.Open(tomlFile); err == nil {
			var rt routeMeta
			if _, err := toml.NewDecoder(f).Decode(&rt); err == nil {
				if rt.Prism.Name != "" {
					pr.PkgName = rt.Prism.Name
				}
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
	Prism struct {
		Name string `toml:"name"`
	} `toml:"prism"`
	Service struct {
		Role string `toml:"role"`
	} `toml:"service"`
	Cache struct {
		Enabled    bool   `toml:"enabled"`
		DefaultTTL string `toml:"default_ttl"`
	} `toml:"cache"`
}

// deriveServices 由协议目录与 [services.<alias>] 派生服务列表。
//
// 默认每个 proto/<name>/ 对应同名服务；[services.<alias>] 通过 proto 指定
// 复用某个协议目录，从而支持同协议多实例。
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
		seen[name] = true
		pr := byProto[proto]
		out = append(out, Service{Name: name, Proto: proto, Role: pr.Role, Cache: pr.Cache})
	}

	// 先按配置声明（字典序稳定）
	names := make([]string, 0, len(cfg.Services))
	for name := range cfg.Services {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		sc := cfg.Services[name]
		proto := sc.Proto
		if proto == "" {
			proto = name
		}
		if _, ok := byProto[proto]; !ok {
			continue
		}
		claim(name, proto)
	}
	// 未被配置声明的协议各生成一个同名服务
	for _, p := range protos {
		claim(p.Name, p.Name)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// defaultRole 在协议 TOML 缺失时使用；真实角色由协议 TOML 决定。
const defaultRole = "server"
