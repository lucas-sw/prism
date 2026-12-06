// Package arch 用 go list -deps 断言七层单向依赖（红线 1）。
package arch

import (
	"os/exec"
	"strings"
	"testing"
)

const mod = "github.com/lucas-sw/prism"

func depsOf(t *testing.T, pkg string) map[string]bool {
	t.Helper()
	out, err := exec.Command("go", "list", "-deps", "-f", "{{.ImportPath}}", pkg).Output()
	if err != nil {
		t.Fatalf("go list %s: %v", pkg, err)
	}
	m := make(map[string]bool)
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			m[line] = true
		}
	}
	return m
}

func TestLayerDependencies(t *testing.T) {
	cases := []struct {
		name      string
		pkg       string
		forbidden []string
	}{
		{
			name: "L1 net 不依赖任何上层",
			pkg:  mod + "/pkg/net",
			forbidden: []string{
				mod + "/pkg/frame", mod + "/pkg/session",
				mod + "/pkg/interaction", mod + "/pkg/assembly",
			},
		},
		{
			name: "L2 frame 不依赖 L3+",
			pkg:  mod + "/pkg/frame",
			forbidden: []string{
				mod + "/pkg/session", mod + "/pkg/interaction", mod + "/pkg/assembly",
			},
		},
		{
			name: "L3 session 不依赖 L4+",
			pkg:  mod + "/pkg/session",
			forbidden: []string{
				mod + "/pkg/interaction", mod + "/pkg/assembly",
			},
		},
		{
			name: "internal/ui 不依赖装配与传输层",
			pkg:  mod + "/internal/ui",
			forbidden: []string{
				mod + "/pkg/assembly", mod + "/pkg/net", mod + "/pkg/session",
			},
		},
		{
			name:      "L4 interaction 不依赖 L6",
			pkg:       mod + "/pkg/interaction",
			forbidden: []string{mod + "/pkg/assembly"},
		},
		{
			name: "L6 assembly 不依赖生成物与命令",
			pkg:  mod + "/pkg/assembly",
			forbidden: []string{
				mod + "/internal/gen", mod + "/cmd",
			},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			deps := depsOf(t, c.pkg)
			for _, bad := range c.forbidden {
				for dep := range deps {
					if dep == bad || strings.HasPrefix(dep, bad+"/") {
						t.Fatalf("%s 依赖了上层 %s", c.pkg, dep)
					}
				}
			}
		})
	}
}

// TestNoProtoInLowerLayers 红线：L2/L3 不得依赖 protobuf。
func TestNoProtoInLowerLayers(t *testing.T) {
	for _, pkg := range []string{mod + "/pkg/frame", mod + "/pkg/session"} {
		deps := depsOf(t, pkg)
		for dep := range deps {
			if strings.HasPrefix(dep, "google.golang.org/protobuf") {
				t.Fatalf("%s 依赖了 protobuf：%s", pkg, dep)
			}
		}
	}
}

// TestFrameworkDoesNotImportBusiness 断言框架包不反向依赖业务代码。
func TestFrameworkDoesNotImportBusiness(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/frame", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
	} {
		deps := depsOf(t, pkg)
		for dep := range deps {
			if strings.HasPrefix(dep, mod+"/internal/ui") {
				continue // internal/ui 属于框架观测层
			}
			if strings.HasPrefix(dep, mod+"/internal/") || strings.HasPrefix(dep, mod+"/cmd/") {
				t.Fatalf("%s 反向依赖了业务/命令包 %s", pkg, dep)
			}
		}
	}
}
