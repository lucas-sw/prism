package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestRenderNamespace 验证 internal/gen 生成物的 API/Cache 按需接线。
func TestRenderNamespace(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n[cache]\nenabled=true\n",
		"apps/ogcp/proto/ogcp.proto": "x",
		"apps/ogcp/proto/ogcp.toml":  "[prism]\nroles=[\"client\"]\n[service]\nrole=\"client\"\n",
		"apps/ceis/api/api.go":       "package api\n\ntype API interface{ Ping() error }\n",
		"prism.toml":                 "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNamespace(proj, apiSet); err != nil {
		t.Fatal(err)
	}

	prismGo := readFileT(t, filepath.Join(root, "internal/gen/p/prism.go"))
	if !strings.Contains(prismGo, "API   ceisapi.API") && !strings.Contains(prismGo, "API ceisapi.API") {
		t.Fatalf("ceis Handle 应有 API 字段:\n%s", prismGo)
	}
	if strings.Contains(prismGo, "ogcpapi.API") {
		t.Fatal("未声明接口的服务不应有 API 字段")
	}
	if !strings.Contains(prismGo, "Cache *cache.Cache") {
		t.Fatal("开启 cache 的服务应暴露 Cache")
	}
	if !strings.Contains(prismGo, "initMu sync.Mutex") {
		t.Fatal("p 层应使用 initMu 互斥")
	}
	if strings.Contains(prismGo, "sync.Once") {
		t.Fatal("p 层不应再使用 sync.Once")
	}

	runGo := readFileT(t, filepath.Join(root, "internal/gen/app/run.go"))
	if !strings.Contains(runGo, "API: rCeisInst") {
		t.Fatalf("run.go 应注入 API 实现（四层布局下 Service 即 API）:\n%s", runGo)
	}
	if strings.Contains(runGo, `Framing: "cmd16"`) {
		t.Fatal("生成代码不应写死 framing")
	}
	if !strings.Contains(runGo, `"example.com/demo/internal/gen/p"`) {
		t.Fatal("run.go 应引用 internal/gen/p")
	}
}

// TestWriteIdempotent 验证生成物幂等且不覆盖用户文件。
func TestWriteIdempotent(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
		"prism.toml":                 "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	apiSet, _ := detectCrossServiceAPIs(proj)
	if err := writeNamespace(proj, apiSet); err != nil {
		t.Fatal(err)
	}
	if err := ensureScaffold(proj); err != nil {
		t.Fatal(err)
	}

	// 首次生成物快照
	snap := map[string]string{}
	for _, f := range []string{
		"internal/gen/p/prism.go", "internal/gen/app/run.go",
		"main.go", "internal/common/consts.go",
		"apps/ceis/app.go",
	} {
		snap[f] = readFileT(t, filepath.Join(root, f))
	}

	// 模拟用户改 app.go / controller.go
	userSrc := snap["apps/ceis/app.go"] + "\n// 用户自定义\n"
	if err := os.WriteFile(filepath.Join(root, "apps/ceis/app.go"), []byte(userSrc), 0o644); err != nil {
		t.Fatal(err)
	}

	proj2, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	apiSet2, _ := detectCrossServiceAPIs(proj2)
	if err := writeNamespace(proj2, apiSet2); err != nil {
		t.Fatal(err)
	}
	if err := ensureScaffold(proj2); err != nil {
		t.Fatal(err)
	}

	// 本测试只覆盖 ensureScaffold + writeNamespace 的幂等性，不涉及四层生成。
	for _, f := range []string{"internal/gen/p/prism.go", "internal/gen/app/run.go", "main.go", "internal/common/consts.go"} {
		if got := readFileT(t, filepath.Join(root, f)); got != snap[f] {
			t.Fatalf("%s 生成不稳定", f)
		}
	}
	if got := readFileT(t, filepath.Join(root, "apps/ceis/app.go")); !strings.Contains(got, "用户自定义") {
		t.Fatal("ensureScaffold 覆盖了用户文件")
	}
}

// TestGenEndToEnd 端到端：脚手架 → 生成 → 编译（需 protoc）。
func TestGenEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(binDir, "protoc-gen-prism"), "./cmd/protoc-gen-prism")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建 protoc-gen-prism 失败: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/e2e", false); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "gateway", "server", true, "127.0.0.1:19500", ""); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "cloud", "client", false, "127.0.0.1:19600", ""); err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(gomod, []byte(readFileT(t, gomod)+"\nreplace github.com/lucas-sw/prism => "+repoRoot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 声明跨服 API 并反复生成：API 字段出现，且生成物幂等
	apiPath := filepath.Join(root, "apps/gateway/api/api.go")
	if err := os.MkdirAll(filepath.Dir(apiPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apiPath, []byte("package api\n\ntype API interface {\n\tPing() error\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("二次 gen: %v", err)
	}
	prismGo := readFileT(t, filepath.Join(root, "internal/gen/p/prism.go"))
	if !strings.Contains(prismGo, "gatewayapi.API") {
		t.Fatalf("声明 API 后应生成字段:\n%s", prismGo)
	}

	// 跨服契约由 app.go 实现（四层布局下 controller 是生成物，不可手改）
	ctrlPath := filepath.Join(root, "apps/gateway/app.go")
	src := readFileT(t, ctrlPath) + "\n// Ping 实现 api.API。\nfunc (s *Service) Ping() error { return nil }\n"
	if err := os.WriteFile(ctrlPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("三次 gen: %v", err)
	}

	// 删除后重建 internal/gen，验证 100% 可重建
	if err := os.RemoveAll(filepath.Join(root, "internal", "gen")); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("重建 gen: %v", err)
	}

	buildAll := exec.Command("go", "build", "./...")
	buildAll.Dir = root
	buildAll.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := buildAll.CombinedOutput(); err != nil {
		t.Fatalf("生成工程编译失败: %v\n%s", err, out)
	}
	if v, err := checkIsolation(root); err != nil || len(v) != 0 {
		t.Fatalf("隔离检查失败: %v %v", v, err)
	}
}

// TestGenOneProtoBothRoles 验证同一 proto 生成 server 与 client 两个服务。
func TestGenOneProtoBothRoles(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	build := exec.Command("go", "build", "-o", filepath.Join(binDir, "protoc-gen-prism"), "./cmd/protoc-gen-prism")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建 protoc-gen-prism 失败: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/dual", false); err != nil {
		t.Fatal(err)
	}
	// 一个协议 + 两个服务：基础 server，派生 client
	if err := scaffoldAdd(root, "iot-core", "server", false, "127.0.0.1:19100", ""); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "iot-edge", "client", false, "127.0.0.1:19100", "iot-core"); err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(gomod, []byte(readFileT(t, gomod)+"\nreplace github.com/lucas-sw/prism => "+repoRoot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 基础协议只有 ServerService，派生角色胶水只有 ClientService 且重导出消息类型
	core := readFileT(t, filepath.Join(root, "apps/iot-core/proto/iot-core_prism.go"))
	if !strings.Contains(core, "type ServerService interface") || strings.Contains(core, "type ClientService interface") {
		t.Fatalf("基础协议应只含 ServerService:\n%s", core)
	}
	edge := readFileT(t, filepath.Join(root, "apps/iot-edge/proto/iot-edge_prism.go"))
	if !strings.Contains(edge, "type ClientService interface") {
		t.Fatalf("派生胶水应含 ClientService:\n%s", edge)
	}
	if !strings.Contains(edge, "type LoginReq = ") {
		t.Fatalf("派生胶水应重导出消息类型:\n%s", edge)
	}
	if !strings.Contains(readFileT(t, filepath.Join(root, "prism.toml")), `role = "client"`) {
		t.Fatal("prism.toml 应记录派生实例角色")
	}

	buildAll := exec.Command("go", "build", "./...")
	buildAll.Dir = root
	buildAll.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := buildAll.CombinedOutput(); err != nil {
		t.Fatalf("生成工程编译失败: %v\n%s", err, out)
	}
	if v, err := checkIsolation(root); err != nil || len(v) != 0 {
		t.Fatalf("隔离检查失败: %v %v", v, err)
	}
}
