package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolateConfig 把用户级配置目录指向临时目录，避免影响真实 ~/.config。
func isolateConfig(t *testing.T) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
}

// TestProxyConfigRoundTrip 验证设置 / 读取 / 清除。
func TestProxyConfigRoundTrip(t *testing.T) {
	isolateConfig(t)

	if got, err := loadProxy(); err != nil || got != "" {
		t.Fatalf("初始应为空，得到 %q err=%v", got, err)
	}

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveProxy(dir); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadProxy(); got != dir {
		t.Fatalf("读取到 %q，期望 %q", got, dir)
	}

	if err := saveProxy(""); err != nil {
		t.Fatal(err)
	}
	if got, _ := loadProxy(); got != "" {
		t.Fatalf("清除后应为空，得到 %q", got)
	}
}

// TestScaffoldInitDefaultUsesGitHub 验证未配置 proxy 时不写 replace（默认 GitHub）。
func TestScaffoldInitDefaultUsesGitHub(t *testing.T) {
	isolateConfig(t)
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	gomod := readFileT(t, filepath.Join(root, "go.mod"))
	if strings.Contains(gomod, "replace github.com/lucas-sw/prism") {
		t.Fatalf("默认不应写入 replace:\n%s", gomod)
	}
	if !strings.Contains(gomod, "github.com/lucas-sw/prism") {
		t.Fatalf("应保留 GitHub 模块路径:\n%s", gomod)
	}
}

// TestScaffoldInitUsesProxyReplace 验证配置为本地目录时写入 replace。
func TestScaffoldInitUsesProxyReplace(t *testing.T) {
	isolateConfig(t)

	prismSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(prismSrc, "go.mod"), []byte("module github.com/lucas-sw/prism\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveProxy(prismSrc); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	gomod := readFileT(t, filepath.Join(root, "go.mod"))
	if !strings.Contains(gomod, "replace github.com/lucas-sw/prism => "+prismSrc) {
		t.Fatalf("应按配置写入 replace => %s:\n%s", prismSrc, gomod)
	}
}

// TestScaffoldInitProxyURLDoesNotWriteReplace 验证模块代理地址不写 replace。
func TestScaffoldInitProxyURLDoesNotWriteReplace(t *testing.T) {
	isolateConfig(t)
	if err := saveProxy("https://proxy.internal.example.com"); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	gomod := readFileT(t, filepath.Join(root, "go.mod"))
	if strings.Contains(gomod, "replace github.com/lucas-sw/prism") {
		t.Fatalf("模块代理地址不应写入 replace:\n%s", gomod)
	}
}
