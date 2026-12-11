// Package archtest 用 go list -deps 断言七层单向依赖与组件隔离红线。
package archtest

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
				mod + "/pkg/wire", mod + "/pkg/session",
				mod + "/pkg/interaction", mod + "/pkg/assembly",
			},
		},
		{
			name: "L2 wire 不依赖 L3+",
			pkg:  mod + "/pkg/wire",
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
			name:      "L4 interaction 不依赖 L6",
			pkg:       mod + "/pkg/interaction",
			forbidden: []string{mod + "/pkg/assembly"},
		},
		{
			name: "L6 assembly 不依赖生成物与命令",
			pkg:  mod + "/pkg/assembly",
			forbidden: []string{
				mod + "/cmd",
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

// TestNoProtoInLowerLayers 红线：L1/L2/L3 不得依赖 protobuf。
func TestNoProtoInLowerLayers(t *testing.T) {
	for _, pkg := range []string{mod + "/pkg/wire", mod + "/pkg/session"} {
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
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
	} {
		deps := depsOf(t, pkg)
		for dep := range deps {
			if strings.HasPrefix(dep, mod+"/cmd/") || dep == mod+"/archtest" {
				t.Fatalf("%s 反向依赖了业务/命令包 %s", pkg, dep)
			}
		}
	}
}

// TestFrameworkHasNoPanel 红线：框架核心是纯后端，不携带任何观测前端或面板实现。
// 面板（Web 页面、静态资源）由工具层（prismtt）负责；核心只暴露 Hook 与观测端点。
func TestFrameworkHasNoPanel(t *testing.T) {
	forbidden := map[string]bool{
		"html/template":     true, // 框架核心不渲染任何页面
		"net/http/httptest": true,
	}
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly", mod + "/cmd/prism",
		mod + "/internal/generate",
	} {
		deps := depsOf(t, pkg)
		for bad := range forbidden {
			if deps[bad] {
				t.Fatalf("%s 依赖了面板相关包 %s", pkg, bad)
			}
		}
	}
}

// TestCacheIsIsolated 红线：pkg/cache 是纯基础组件，不得依赖任何框架层。
func TestCacheIsIsolated(t *testing.T) {
	forbidden := []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
		mod + "/cmd/", mod + "/archtest",
		"google.golang.org/protobuf",
	}
	deps := depsOf(t, mod+"/pkg/cache")
	for _, bad := range forbidden {
		for dep := range deps {
			if dep == bad || strings.HasPrefix(dep, bad) {
				t.Fatalf("pkg/cache 依赖了 %s", dep)
			}
		}
	}
}

// TestFrameworkDoesNotDependOnCache 红线：缓存是可选组件，框架层不得反向依赖。
func TestFrameworkDoesNotDependOnCache(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly", mod + "/cmd/prism",
	} {
		deps := depsOf(t, pkg)
		if deps[mod+"/pkg/cache"] {
			t.Fatalf("%s 反向依赖了 pkg/cache", pkg)
		}
	}
}

// TestDBIsIsolated 红线：pkg/db 是纯数据层，不得依赖框架业务层。
func TestDBIsIsolated(t *testing.T) {
	forbidden := []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
		mod + "/cmd/", mod + "/archtest",
		"google.golang.org/protobuf",
	}
	deps := depsOf(t, mod+"/pkg/db")
	for _, bad := range forbidden {
		for dep := range deps {
			if dep == bad || strings.HasPrefix(dep, bad) {
				t.Fatalf("pkg/db 依赖了 %s", dep)
			}
		}
	}
}

// TestHTTPProxyIsIsolated 红线：pkg/httpproxy 是纯基础设施，只依赖标准库。
func TestHTTPProxyIsIsolated(t *testing.T) {
	forbidden := []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
		mod + "/pkg/cache", mod + "/pkg/db",
		mod + "/cmd/", mod + "/archtest",
		mod + "/pkg/assembly",
		"google.golang.org/protobuf",
	}
	deps := depsOf(t, mod+"/pkg/httpproxy")
	// 允许依赖 pkg/log（结构化日志）与 pkg/trace；其余框架层一律禁止。
	for _, bad := range forbidden {
		for dep := range deps {
			if dep == bad || strings.HasPrefix(dep, bad) {
				t.Fatalf("pkg/httpproxy 依赖了 %s", dep)
			}
		}
	}
}

// TestFrameworkDoesNotDependOnHTTPProxy 红线：HTTP 代理是可选组件，框架层不得反向依赖。
func TestFrameworkDoesNotDependOnHTTPProxy(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly", mod + "/cmd/prism",
	} {
		deps := depsOf(t, pkg)
		if deps[mod+"/pkg/httpproxy"] {
			t.Fatalf("%s 反向依赖了 pkg/httpproxy", pkg)
		}
	}
}

// TestFrameworkDoesNotDependOnDB 红线：数据层是可选组件，框架层不得反向依赖。
func TestFrameworkDoesNotDependOnDB(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly", mod + "/cmd/prism",
	} {
		deps := depsOf(t, pkg)
		if deps[mod+"/pkg/db"] {
			t.Fatalf("%s 反向依赖了 pkg/db", pkg)
		}
	}
}

// TestCoreStackDoesNotImportOptionalOrAssembly 红线：
// L1–L5 核心通信栈不得依赖可选基础设施（cache/db）、装配层或 CLI。
func TestCoreStackDoesNotImportOptionalOrAssembly(t *testing.T) {
	forbidden := []string{
		mod + "/pkg/cache",
		mod + "/pkg/db",
		mod + "/pkg/httpproxy",
		mod + "/pkg/assembly",
		mod + "/cmd/prism",
	}
	for _, pkg := range []string{
		mod + "/pkg/net",
		mod + "/pkg/wire",
		mod + "/pkg/session",
		mod + "/pkg/interaction",
		mod + "/internal/generate",
	} {
		deps := depsOf(t, pkg)
		for _, bad := range forbidden {
			if deps[bad] {
				t.Fatalf("%s 依赖了禁止的 %s", pkg, bad)
			}
		}
	}
}

// TestOptionalInfraHasNoReverseCoupling 红线：可选基础设施与通信核心零耦合。
func TestOptionalInfraHasNoReverseCoupling(t *testing.T) {
	core := []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly",
		mod + "/cmd/prism", mod + "/internal/generate",
	}
	for _, infra := range []string{mod + "/pkg/cache", mod + "/pkg/db", mod + "/pkg/httpproxy"} {
		deps := depsOf(t, infra)
		for _, bad := range core {
			if deps[bad] {
				t.Fatalf("%s 反向依赖了 %s", infra, bad)
			}
		}
	}
}

// TestLayerOrderIsStrictlyBottomUp 红线：L1→L4 严格自底向上，无逆向依赖。
func TestLayerOrderIsStrictlyBottomUp(t *testing.T) {
	layers := []string{
		mod + "/pkg/net",
		mod + "/pkg/wire",
		mod + "/pkg/session",
		mod + "/pkg/interaction",
	}
	for i, pkg := range layers {
		deps := depsOf(t, pkg)
		// 只允许依赖更低的层（索引更小）；同层以上（含自身）一律禁止
		for j := i; j < len(layers); j++ {
			if pkg == layers[j] {
				continue
			}
			if deps[layers[j]] {
				t.Fatalf("%s（L%d）依赖了同层或更高的 %s（L%d）", pkg, i+1, layers[j], j+1)
			}
		}
		for dep := range deps {
			if strings.HasPrefix(dep, mod+"/cmd/") || dep == mod+"/archtest" {
				t.Fatalf("%s 依赖了业务/命令包 %s", pkg, dep)
			}
		}
	}
}

// TestJobsIsIsolated 红线：pkg/jobs 是任务持久化实现，只允许依赖 pkg/interaction。
func TestJobsIsIsolated(t *testing.T) {
	forbidden := []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/assembly", mod + "/cmd/", mod + "/archtest",
	}
	deps := depsOf(t, mod+"/pkg/jobs")
	for _, bad := range forbidden {
		for dep := range deps {
			if dep == bad || strings.HasPrefix(dep, bad) {
				t.Fatalf("pkg/jobs 依赖了 %s", dep)
			}
		}
	}
}

// TestFrameworkDoesNotDependOnJobs 红线：任务持久化是可选组件，框架层不得反向依赖。
func TestFrameworkDoesNotDependOnJobs(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/net", mod + "/pkg/wire", mod + "/pkg/session",
		mod + "/pkg/interaction", mod + "/pkg/assembly", mod + "/cmd/prism",
	} {
		if depsOf(t, pkg)[mod+"/pkg/jobs"] {
			t.Fatalf("%s 反向依赖了 pkg/jobs", pkg)
		}
	}
}

// TestHTTPProxyPackageLayers 锁定 httpproxy 的包布局：
// server 只处理 HTTP，oss 只处理上游，二者不能互相 import，也不能
// 把编排/存储/worker 拉到同一层。
func TestHTTPProxyPackageLayers(t *testing.T) {
	cases := []struct {
		name      string
		pkg       string
		forbidden []string
	}{
		{
			name: "server 不依赖上游驱动与编排",
			pkg:  mod + "/pkg/httpproxy/server",
			forbidden: []string{
				mod + "/pkg/httpproxy/oss",
				mod + "/pkg/httpproxy/internal/bus",
				mod + "/pkg/httpproxy/internal/worker",
				mod + "/pkg/httpproxy/internal/store",
			},
		},
		{
			name: "oss 不依赖 server/编排/存储",
			pkg:  mod + "/pkg/httpproxy/oss",
			forbidden: []string{
				mod + "/pkg/httpproxy/server",
				mod + "/pkg/httpproxy/internal/bus",
				mod + "/pkg/httpproxy/internal/worker",
				mod + "/pkg/httpproxy/internal/store",
				mod + "/pkg/httpproxy/internal/entry",
			},
		},
		{
			name: "drivers 不依赖 server、编排或存储",
			pkg:  mod + "/pkg/httpproxy/cos",
			forbidden: []string{
				mod + "/pkg/httpproxy/server",
				mod + "/pkg/httpproxy/internal/bus",
				mod + "/pkg/httpproxy/internal/worker",
				mod + "/pkg/httpproxy/internal/store",
				mod + "/pkg/httpproxy/internal/entry",
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			deps := depsOf(t, c.pkg)
			for _, bad := range c.forbidden {
				if deps[bad] {
					t.Fatalf("%s 依赖了 %s", c.pkg, bad)
				}
			}
		})
	}
}

// TestHTTPProxyPublicPackagesDoNotImportInternal 锁死 public 子包边界。
func TestHTTPProxyPublicPackagesDoNotImportInternal(t *testing.T) {
	for _, pkg := range []string{
		mod + "/pkg/httpproxy/contract",
		mod + "/pkg/httpproxy/httputil",
		mod + "/pkg/httpproxy/origin",
		mod + "/pkg/httpproxy/server",
		mod + "/pkg/httpproxy/oss",
		mod + "/pkg/httpproxy/cos",
		mod + "/pkg/httpproxy/obs",
		mod + "/pkg/httpproxy/kodo",
		mod + "/pkg/httpproxy/s3",
		mod + "/pkg/httpproxy/httporigin",
		mod + "/pkg/httpproxy/urlorigin",
		mod + "/pkg/httpproxy/fileorigin",
	} {
		deps := depsOf(t, pkg)
		for dep := range deps {
			if strings.Contains(dep, "/pkg/httpproxy/internal/") {
				t.Fatalf("%s 依赖了 internal 包 %s", pkg, dep)
			}
		}
	}
}
