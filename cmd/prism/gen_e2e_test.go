//go:build e2e

package main

// 重量级端到端测试：真实调用 protoc 与进程内生成器，再编译整个工程。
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

// writeE2EProject 构造一个 configs 模式工程（一份 proto + 一份/多份契约）。
func writeE2EProject(t *testing.T, module, group string, contracts map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+module+"\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "contracts", group)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	proto := "syntax = \"proto3\";\npackage " + group + ";\n" +
		"option go_package = \"" + module + "/protocol/" + group + ";" + group + "pb\";\n\n" +
		"message LoginReq { string client_id = 1; }\n" +
		"message LoginAns { bool ok = 1; }\n"
	if err := os.WriteFile(filepath.Join(dir, group+".proto"), []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, body := range contracts {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(gomod, []byte(readFileT(t, gomod)+"\nreplace github.com/lucas-sw/prism => "+repoRoot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldInit(root, module, true); err != nil {
		t.Fatalf("init: %v", err)
	}
	return root
}

// contractServer 返回一份最小 server 契约。
func contractServer(port int, group string) string {
	return "port = " + itoa(port) + "\n\n[[command]]\n" +
		"group = \"" + group + "\"\ninitiator = \"client\"\n" +
		"req_cmd = 0x01\nreq_msg = \"LoginReq\"\n" +
		"resp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
}

// contractClient 返回一份最小 client 契约（多一行 target）。
func contractClient(port int, group, target string) string {
	return "port = " + itoa(port) + "\ntarget = \"" + target + "\"\n\n[[command]]\n" +
		"group = \"" + group + "\"\ninitiator = \"client\"\n" +
		"req_cmd = 0x01\nreq_msg = \"LoginReq\"\n" +
		"resp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
}

// TestGenEndToEnd 端到端：契约 → 生成 → 声明 API → 重建 → 编译（需 protoc）。
func TestGenEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	root := writeE2EProject(t, "example.com/e2e", "gateway", map[string]string{
		"gateway.server.toml": contractServer(19500, "gateway"),
		"gateway.client.toml": contractClient(19500, "gateway", "gateway-server"),
	})

	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}
	// 协议产物落 protocol/<group>/，且不再有中间 route TOML
	if _, err := os.Stat(filepath.Join(root, "internal", "pb", "gateway", "gateway.pb.go")); err != nil {
		t.Fatalf("缺少 internal/pb/gateway/gateway.pb.go: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "pb", "gateway", "gateway.toml")); err == nil {
		t.Fatal("internal/pb/ 下不应再生成 route TOML")
	}

	// 声明跨服 API，二次生成应出现字段
	apiPath := filepath.Join(root, "apps/gateway-server/api/api.go")
	if err := os.MkdirAll(filepath.Dir(apiPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(apiPath, []byte("package api\n\ntype API interface {\n\tPing() error\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("二次 gen: %v", err)
	}
	// 自身 app 的 API 由 bootstrap 持有 impler，门面不暴露（避免自引用循环）；
	// 这里验证声明后仍能编译通过，且门面不含该字段。
	prismGo := readFileT(t, filepath.Join(root, "apps/gateway-server/internal/gen/p/prism.go"))
	if strings.Contains(prismGo, "API ") {
		t.Fatalf("门面不应暴露自身 API 字段:\n%s", prismGo)
	}

	// 跨服契约由 app.go 实现（app.go 是用户所有的装配壳，仅首次写入）
	appPath := filepath.Join(root, "apps/gateway-server/internal/app.go")
	src := readFileT(t, appPath) + "\n// Ping 实现 api.API。\nfunc (s *Service) Ping() error { return nil }\n"
	if err := os.WriteFile(appPath, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("三次 gen: %v", err)
	}

	// 删除后重建 internal/gen，验证 100% 可重建
	if err := os.RemoveAll(filepath.Join(root, "apps/gateway-server/internal", "gen")); err != nil {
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

// TestGenFieldTypesCompile 覆盖四种历史故障字段，端到端验证生成代码可编译：
// 空消息、enum、repeated message、map<string,string>。
func TestGenFieldTypesCompile(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	root := t.TempDir()
	module := "example.com/fieldtypes"
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+module+"\n\ngo 1.21\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(root, "contracts", "dev")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	proto := `syntax = "proto3";
package dev;
option go_package = "` + module + `/protocol/dev;devpb";

enum Phase {
  PHASE_UNKNOWN = 0;
  PHASE_RUNNING = 1;
}

message Task { string name = 1; }

message EnumReq { string id = 1; Phase phase = 2; }
message EnumAns { bool ok = 1; }

message TaskReq { string id = 1; repeated Task tasks = 2; }
message TaskAns { bool ok = 1; }

message MapReq { string id = 1; map<string, string> params = 2; }
message MapAns { bool ok = 1; }

message EmptyReq {}
message EmptyAns { bool ok = 1; }
`
	if err := os.WriteFile(filepath.Join(dir, "dev.proto"), []byte(proto), 0o644); err != nil {
		t.Fatal(err)
	}
	toml := `app  = "dev-server"
port = 19511
`
	cmds := []struct{ group, req, resp string }{
		{"enum", "EnumReq", "EnumAns"},
		{"tasks", "TaskReq", "TaskAns"},
		{"maps", "MapReq", "MapAns"},
		{"empty", "EmptyReq", "EmptyAns"},
	}
	for i, c := range cmds {
		toml += "\n[[command]]\n" +
			"group = \"" + c.group + "\"\ninitiator = \"client\"\n" +
			"req_cmd = 0x" + hexByte(0x10+i) + "\nreq_msg = \"" + c.req + "\"\n" +
			"resp_cmd = 0x" + hexByte(0x90+i) + "\nresp_msg = \"" + c.resp + "\"\n"
		if i == 0 {
			toml += "bind_field = \"id\"\n"
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "dev.server.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(gomod, []byte(readFileT(t, gomod)+"\nreplace github.com/lucas-sw/prism => "+repoRoot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldInit(root, module, true); err != nil {
		t.Fatalf("init: %v", err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 生成物必须是整对象签名
	svcPath := filepath.Join(root, "apps/dev-server/internal/service/enum/service.go")
	svc := readFileT(t, svcPath)
	if !strings.Contains(svc, "req *pb.EnumReq") {
		t.Fatalf("service 应接收整对象请求:\n%s", svc)
	}

	// 消息代码在 internal/pb/<group>/，包名 <group>pb，且没有 go_package 强依赖
	pbPath := filepath.Join(root, "internal", "pb", "dev", "dev.pb.go")
	if _, err := os.Stat(pbPath); err != nil {
		t.Fatalf("缺少 %s: %v", pbPath, err)
	}
	if !strings.Contains(readFileT(t, pbPath), "package devpb") {
		t.Fatalf("pb 包名应为 devpb:\n%s", pbPath)
	}
	// 任何目录下都不得残留 route .toml
	var strayTOML []string
	_ = filepath.WalkDir(filepath.Join(root, "internal"), func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && strings.HasSuffix(d.Name(), ".toml") {
			strayTOML = append(strayTOML, p)
		}
		return nil
	})
	if len(strayTOML) > 0 {
		t.Fatalf("internal/ 下不应出现 .toml: %v", strayTOML)
	}

	// 重复 gen：service 保留用户实现，controller 与 pb 被更新
	orig := readFileT(t, svcPath)
	if err := os.WriteFile(svcPath, []byte(orig+"\n// 用户实现\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(root, "apps/dev-server/internal/controller/enum/controller.go")); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("重复 gen: %v", err)
	}
	if !strings.Contains(readFileT(t, svcPath), "用户实现") {
		t.Fatal("gen 覆盖了用户手写的 service 实现")
	}
	if _, err := os.Stat(filepath.Join(root, "apps/dev-server/internal/controller/enum/controller.go")); err != nil {
		t.Fatalf("gen 未重建 controller: %v", err)
	}

	buildAll := exec.Command("go", "build", "./...")
	buildAll.Dir = root
	buildAll.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := buildAll.CombinedOutput(); err != nil {
		t.Fatalf("生成工程编译失败: %v\n%s", err, out)
	}
}

// hexByte 把字节渲染为两位十六进制。
func hexByte(v int) string {
	const digits = "0123456789ABCDEF"
	return string([]byte{digits[v>>4&0xF], digits[v&0xF]})
}

// TestGenOneProtoBothRoles 验证同一 proto 由两份契约产出 server 与 client 两个服务。
func TestGenOneProtoBothRoles(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	root := writeE2EProject(t, "example.com/dual", "iot", map[string]string{
		"iot.server.toml": contractServer(19100, "iot"),
		"iot.client.toml": contractClient(19100, "iot", "iot-server"),
	})

	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 双端胶水分别落在 protocol/<group>/{server,client}
	for _, f := range []string{
		"internal/pb/iot/server/iot_prism.go",
		"internal/pb/iot/client/iot_prism.go",
	} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少 %s: %v", f, err)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal", "pb", "iot", "iot.toml")); err == nil {
		t.Fatal("internal/pb/ 下不应再生成 route TOML")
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
