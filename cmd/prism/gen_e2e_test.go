//go:build e2e

package main

// 重量级端到端测试：会构建 protoc-gen-prism 并调用 go build。
// 与 `go test -race ./...` 并发执行会互相干扰，故用 e2e 标签隔离。
//
//	go test -tags e2e ./cmd/prism -run 'TestGenEndToEnd|TestGenOneProtoBothRoles'

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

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
	build.Env = append(os.Environ(), "GOCACHE="+filepath.Join(os.TempDir(), "prism-e2e-gocache"))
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
	build.Env = append(os.Environ(), "GOCACHE="+filepath.Join(os.TempDir(), "prism-e2e-gocache"))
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
