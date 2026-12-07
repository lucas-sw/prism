//go:build e2e

package main

// 本文件是重量级的生成-编译集成测试，需要 protoc 且会调用 go build。
//
// 它与 `go test -race ./...` 并发执行会互相干扰（共享模块缓存与编译进程），
// 因此用 e2e 构建标签隔离，只在验收脚本中显式启用：
//
//	go test -tags e2e ./cmd/prism -run TestConfigsModeGenBuild

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestConfigsModeGenBuild 是完整链路回归：init → gen → go build。
//
// 需要 protoc 与 protoc-gen-go；缺失时跳过。
func TestConfigsModeGenBuild(t *testing.T) {
	for _, bin := range []string{"protoc", "protoc-gen-go"} {
		if _, err := exec.LookPath(bin); err != nil {
			t.Skipf("缺少 %s，跳过全链路测试", bin)
		}
	}

	root := writeConfigsProject(t, "dev", legalProto("dev"))

	// 明确使用仓库内的插件，避免 PATH 中的其它版本干扰。
	repo, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	data, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	patched := string(data) + "\nreplace github.com/lucas-sw/prism => " + repo + "\n"
	if err := os.WriteFile(gomod, []byte(patched), 0o644); err != nil {
		t.Fatal(err)
	}

	// prism gen
	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}

	// 根目录必须干净
	if _, err := os.Stat(filepath.Join(root, "prism.toml")); err == nil {
		t.Fatal("gen 后不应出现 prism.toml")
	}
	// 协议产物应落在 protocol/<name>/
	if _, err := os.Stat(filepath.Join(root, "internal", "pb", "dev", "dev.pb.go")); err != nil {
		t.Fatalf("缺少 internal/pb/dev/dev.pb.go: %v", err)
	}

	// go mod tidy + go build（使用独立的构建缓存，避免与其它测试争用）
	runGo(t, root, "mod", "tidy")
	runGo(t, root, "build", "./...")
}

// runGo 在 dir 下执行 go 命令，失败即 Fatal。
func runGo(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("go", args...)
	cmd.Dir = dir
	// 独立构建缓存：避免与并行运行的其它包争用同一 GOCACHE。
	cacheDir := filepath.Join(os.TempDir(), "prism-e2e-gocache")
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod", "GOCACHE="+cacheDir)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go %s 失败: %v\n%s", strings.Join(args, " "), err, out)
	}
}
