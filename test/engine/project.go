// Package engine 是协议验收引擎：起沙箱、跑 Flow、判定结果。
package engine

import (
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// ProjectInfo 描述一个待测项目的静态信息。
type ProjectInfo struct {
	Name     string   `json:"name"`
	Root     string   `json:"root"`
	Proto    string   `json:"proto"`
	Commands int      `json:"commands"`
	Groups   []string `json:"groups"`
	Missing  []string `json:"missing"` // 缺失的生成物
}

// InspectProject 检查项目的生成物是否齐全。
func InspectProject(root string) (ProjectInfo, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return ProjectInfo{}, err
	}
	info := ProjectInfo{Name: filepath.Base(abs), Root: abs}

	// proto
	protos, _ := filepath.Glob(filepath.Join(abs, "proto", "*.proto"))
	if len(protos) == 0 {
		info.Missing = append(info.Missing, "proto/*.proto")
	} else {
		info.Proto = filepath.Base(protos[0])
	}

	// 生成的 z_protocol.pb.go
	gen, _ := filepath.Glob(filepath.Join(abs, "gen", "*", "*", "z_protocol.pb.go"))
	if len(gen) == 0 {
		info.Missing = append(info.Missing, "gen/*/*/z_protocol.pb.go")
	}

	// 内部 pb
	pb, _ := filepath.Glob(filepath.Join(abs, "internal", "pb", "*", "*.pb.go"))
	if len(pb) == 0 {
		info.Missing = append(info.Missing, "internal/pb/*/*.pb.go")
	}

	// schema（prism_test 目录）
	sch, _ := filepath.Glob(filepath.Join(abs, "prism_test", "z_*_schema.json"))
	if len(sch) == 0 {
		info.Missing = append(info.Missing, "prism_test/z_*_schema.json")
	}

	// 从 toml 读命令数
	tomls, _ := filepath.Glob(filepath.Join(abs, "proto", "*.toml"))
	if len(tomls) > 0 {
		var rt struct {
			Command []struct {
				Group string `toml:"group"`
			} `toml:"command"`
		}
		if _, err := toml.DecodeFile(tomls[0], &rt); err == nil {
			info.Commands = len(rt.Command)
			seen := map[string]bool{}
			for _, c := range rt.Command {
				if c.Group != "" && !seen[c.Group] {
					seen[c.Group] = true
					info.Groups = append(info.Groups, c.Group)
				}
			}
		}
	}
	return info, nil
}


