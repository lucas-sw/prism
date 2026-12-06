package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeProject 在临时目录构造一个最小工程。
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

// TestDiscoverSingle 验证单服务发现。
func TestDiscoverSingle(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                "module example.com/demo\n\ngo 1.21\n",
		"proto/ceis/ceis.proto": "syntax = \"proto3\";\npackage ceis;\n",
		"proto/ceis/ceis.toml":  "[prism]\nroles=[\"server\"]\nname=\"ceis\"\n[service]\nrole=\"server\"\n",
		"prism.toml":            "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if proj.Module != "example.com/demo" {
		t.Fatalf("module = %q", proj.Module)
	}
	if len(proj.Protos) != 1 || proj.Protos[0].Name != "ceis" || proj.Protos[0].Role != "server" {
		t.Fatalf("protos = %+v", proj.Protos)
	}
	if len(proj.Services) != 1 || proj.Services[0].Name != "ceis" {
		t.Fatalf("services = %+v", proj.Services)
	}
}

// TestDiscoverMultiService 验证多协议多服务（含 cache 与 client 角色）。
func TestDiscoverMultiService(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                "module example.com/demo\n\ngo 1.21\n",
		"proto/ceis/ceis.proto": "x",
		"proto/ceis/ceis.toml":  "[prism]\nroles=[\"server\"]\nname=\"ceis\"\n[service]\nrole=\"server\"\n[cache]\nenabled=true\n",
		"proto/ogcp/ogcp.proto": "x",
		"proto/ogcp/ogcp.toml":  "[prism]\nroles=[\"client\"]\nname=\"ogcp\"\n[service]\nrole=\"client\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(proj.Services) != 2 {
		t.Fatalf("services = %+v", proj.Services)
	}
	byName := map[string]Service{}
	for _, s := range proj.Services {
		byName[s.Name] = s
	}
	if !byName["ceis"].Cache || byName["ceis"].Role != "server" {
		t.Fatalf("ceis 服务解析错误: %+v", byName["ceis"])
	}
	if byName["ogcp"].Role != "client" || byName["ogcp"].Cache {
		t.Fatalf("ogcp 服务解析错误: %+v", byName["ogcp"])
	}
	if byName["ceis"].SvcVar() != "SvcCeis" && byName["ceis"].SvcVar() != "SvcCEIS" {
		t.Fatalf("SvcVar = %q", byName["ceis"].SvcVar())
	}
}

// TestDiscoverSameProtoDerived 验证同协议派生多实例。
func TestDiscoverSameProtoDerived(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                "module example.com/demo\n\ngo 1.21\n",
		"proto/ogcp/ogcp.proto": "x",
		"proto/ogcp/ogcp.toml":  "[prism]\nroles=[\"client\"]\nname=\"ogcp\"\n[service]\nrole=\"client\"\n",
		"prism.toml": `[services.ogcp]
dial = "127.0.0.1:19200"

[services.ogcp_backup]
proto = "ogcp"
dial = "127.0.0.1:19201"
`,
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(proj.Services) != 2 {
		t.Fatalf("services = %+v", proj.Services)
	}
	if proj.Services[0].Name != "ogcp" || proj.Services[1].Name != "ogcp_backup" {
		t.Fatalf("服务名或顺序不符: %+v", proj.Services)
	}
	if proj.Services[1].Proto != "ogcp" {
		t.Fatalf("派生服务应复用 ogcp 协议: %+v", proj.Services[1])
	}
	if proj.Services[1].SvcVar() != "SvcOgcpBackup" {
		t.Fatalf("SvcVar = %q", proj.Services[1].SvcVar())
	}
}

// TestCheckIsolation 覆盖 3 条红线的正反例。
func TestCheckIsolation(t *testing.T) {
	base := map[string]string{
		"go.mod":                        "module example.com/demo\n\ngo 1.21\n",
		"internal/service/ceis/ceis.go": "package ceis\n",
		"internal/service/ogcp/ogcp.go": "package ogcp\n",
		"internal/p/prism.go":           "package p\n",
		"internal/app/run.go":           "package app\n",
	}
	cases := []struct {
		name  string
		files map[string]string
		want  int
	}{
		{"干净工程", nil, 0},
		{"service 引用其他 service", map[string]string{
			"internal/service/ogcp/bad.go": "package ogcp\n\nimport _ \"example.com/demo/internal/service/ceis\"\n",
		}, 1},
		{"service 引用自身允许", map[string]string{
			"internal/service/ceis/extra.go": "package ceis\n\nvar _ = 1\n",
		}, 0},
		{"p 引用 service", map[string]string{
			"internal/p/bad.go": "package p\n\nimport _ \"example.com/demo/internal/service/ceis\"\n",
		}, 1},
		{"p 引用 app", map[string]string{
			"internal/p/bad2.go": "package p\n\nimport _ \"example.com/demo/internal/app\"\n",
		}, 1},
		{"infra 引用 p", map[string]string{
			"internal/infra/x/x.go": "package x\n\nimport _ \"example.com/demo/internal/p\"\n",
		}, 1},
		{"infra 引用 service", map[string]string{
			"internal/infra/x/y.go": "package x\n\nimport _ \"example.com/demo/internal/service/ceis\"\n",
		}, 1},
		{"服务子包引用所属服务允许", map[string]string{
			"internal/service/ceis/sub/sub.go": "package sub\n\nimport _ \"example.com/demo/internal/service/ceis\"\n",
		}, 0},
		{"服务子包引用其他服务拦截", map[string]string{
			"internal/service/ceis/sub/sub.go": "package sub\n\nimport _ \"example.com/demo/internal/service/ogcp\"\n",
		}, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range base {
				files[k] = v
			}
			for k, v := range c.files {
				files[k] = v
			}
			root := writeProject(t, files)
			v, err := checkIsolation(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(v) != c.want {
				t.Fatalf("violations = %v, want %d", v, c.want)
			}
		})
	}
}

// TestAssembleIdempotent 验证重复装配不覆盖用户文件、生成物稳定。
func TestAssembleIdempotent(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                "module example.com/demo\n\ngo 1.21\n",
		"proto/ceis/ceis.proto": "x",
		"proto/ceis/ceis.toml":  "[prism]\nroles=[\"server\"]\nname=\"ceis\"\n[service]\nrole=\"server\"\n",
		"prism.toml":            "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := assemble(proj, false); err != nil {
		t.Fatal(err)
	}

	userFiles := []string{
		"main.go",
		filepath.Join("internal", "p", "p.go"),
		filepath.Join("internal", "p", "ceis_api.go"),
		filepath.Join("internal", "service", "ceis", "ceis.go"),
	}
	custom := "\n// 用户自定义\n"
	for _, f := range userFiles {
		path := filepath.Join(root, f)
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("缺少生成文件 %s: %v", f, err)
		}
		if err := os.WriteFile(path, append(data, []byte(custom)...), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	genFiles := []string{
		filepath.Join("internal", "p", "prism.go"),
		filepath.Join("internal", "app", "run.go"),
	}
	before := map[string]string{}
	for _, f := range genFiles {
		data, err := os.ReadFile(filepath.Join(root, f))
		if err != nil {
			t.Fatal(err)
		}
		before[f] = string(data)
	}

	proj2, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := assemble(proj2, false); err != nil {
		t.Fatal(err)
	}

	for _, f := range userFiles {
		data, _ := os.ReadFile(filepath.Join(root, f))
		if !strings.HasSuffix(string(data), custom) {
			t.Fatalf("%s 被覆盖", f)
		}
	}
	for _, f := range genFiles {
		data, _ := os.ReadFile(filepath.Join(root, f))
		if string(data) != before[f] {
			t.Fatalf("%s 生成不稳定", f)
		}
	}
}

// TestScaffoldAdd 验证 add 生成可用的协议与契约文件。
func TestScaffoldAdd(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod": "module example.com/demo\n\ngo 1.21\n",
	})
	if err := scaffoldAdd(root, "ceis", "server", true, ""); err != nil {
		t.Fatal(err)
	}
	protoData, err := os.ReadFile(filepath.Join(root, "proto", "ceis", "ceis.proto"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(protoData), "option go_package = \"example.com/demo/internal/api/ceis;ceisapi\"") {
		t.Fatalf("go_package 不符: %s", protoData)
	}
	tomlData, err := os.ReadFile(filepath.Join(root, "proto", "ceis", "ceis.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(tomlData), "role = \"server\"") || !strings.Contains(string(tomlData), "[cache]") {
		t.Fatalf("契约文件不符: %s", tomlData)
	}
	// 重复 add 不覆盖
	if err := os.WriteFile(filepath.Join(root, "proto", "ceis", "ceis.proto"), []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, ""); err != nil {
		t.Fatal(err)
	}
	again, _ := os.ReadFile(filepath.Join(root, "proto", "ceis", "ceis.proto"))
	if string(again) != "custom" {
		t.Fatal("重复 add 覆盖了用户协议文件")
	}
}

// TestGenEndToEnd 端到端：双服务工程（ceis server+cache / ogcp client）
// 生成 → 编译 → check → 交叉引用 cache 后再次编译。
// 依赖本机 protoc 与可构建的 protoc-gen-prism，缺失时跳过。
func TestGenEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}

	// 构建插件到临时目录并加入 PATH
	binDir := t.TempDir()
	plugin := filepath.Join(binDir, "protoc-gen-prism")
	build := exec.Command("go", "build", "-o", plugin, "./cmd/protoc-gen-prism")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建 protoc-gen-prism 失败，跳过: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/e2e"); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, "127.0.0.1:19100"); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ogcp", "client", false, "127.0.0.1:19100"); err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	data, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	replace := "\nreplace github.com/lucas-sw/prism => " + repoRoot + "\n"
	if err := os.WriteFile(gomod, append(data, []byte(replace)...), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 生成物齐全
	for _, f := range []string{
		filepath.Join("internal", "api", "ceis", "ceis.pb.go"),
		filepath.Join("internal", "api", "ceis", "prism.pb.go"),
		filepath.Join("internal", "p", "prism.go"),
		filepath.Join("internal", "app", "run.go"),
		filepath.Join("internal", "service", "ceis", "ceis.go"),
		"main.go",
	} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少生成文件 %s", f)
		}
	}

	// 开启 cache 的服务句柄必须暴露 *cache.Cache
	prismGo, _ := os.ReadFile(filepath.Join(root, "internal", "p", "prism.go"))
	if !strings.Contains(string(prismGo), "Cache *cache.Cache") {
		t.Fatal("开启 cache 的服务未暴露 Cache 句柄")
	}

	// 交叉引用其他服务与缓存，验证生成代码可用
	cross := `package ogcp

import (
	"context"

	"example.com/e2e/internal/p"
)

func crossService(ctx context.Context) {
	if p.SvcCeis.Cache != nil {
		p.SvcCeis.Cache.Set("k", []byte("v"))
		_, _ = p.SvcCeis.Cache.Get("k")
		_ = p.SvcCeis.Cache.Has("k")
	}
	var _ = p.SvcCeis.API
	_ = p.SvcCeis.Out
}
`
	if err := os.WriteFile(filepath.Join(root, "internal", "service", "ogcp", "cross.go"), []byte(cross), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "internal", "service", "ceis", "use.go"),
		[]byte("package ceis\n\nimport \"context\"\n\nfunc warm(ctx context.Context) { _ = ctx }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 编译整工程
	buildAll := exec.Command("go", "build", "./...")
	buildAll.Dir = root
	buildAll.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := buildAll.CombinedOutput(); err != nil {
		t.Fatalf("生成工程编译失败: %v\n%s", err, out)
	}

	// 隔离检查通过
	if v, err := checkIsolation(root); err != nil || len(v) != 0 {
		t.Fatalf("隔离检查失败: %v %v", v, err)
	}

	// 再次生成：生成物幂等、用户文件不被覆盖
	genBefore, _ := os.ReadFile(filepath.Join(root, "internal", "app", "run.go"))
	crossBefore, _ := os.ReadFile(filepath.Join(root, "internal", "service", "ogcp", "cross.go"))
	if err := generate(root, false); err != nil {
		t.Fatalf("二次 gen: %v", err)
	}
	genAfter, _ := os.ReadFile(filepath.Join(root, "internal", "app", "run.go"))
	crossAfter, _ := os.ReadFile(filepath.Join(root, "internal", "service", "ogcp", "cross.go"))
	if string(genBefore) != string(genAfter) {
		t.Fatal("生成物不幂等")
	}
	if string(crossBefore) != string(crossAfter) {
		t.Fatal("用户文件被覆盖")
	}
}
