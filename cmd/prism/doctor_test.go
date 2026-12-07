package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChecksCoverCoreTools(t *testing.T) {
	cs := checks()
	want := map[string]bool{
		"go": false, "protoc": false, "protoc-gen-go": false, "protoc-gen-prism": false,
	}
	for _, c := range cs {
		if _, ok := want[c.name]; ok {
			want[c.name] = true
		}
		if c.required && c.hint == "" {
			t.Fatalf("%s: 必需项缺少 hint", c.name)
		}
	}
	for name, found := range want {
		if !found {
			t.Fatalf("缺少检查项 %s", name)
		}
	}
}

func TestFixCommandsAreWellFormed(t *testing.T) {
	for _, c := range checks() {
		if len(c.fix) == 0 {
			continue
		}
		if c.fix[0] != "go" || c.fix[1] != "install" {
			t.Fatalf("%s: 意外的修复命令 %v", c.name, c.fix)
		}
	}
}

func TestRunDoctorReportsMissing(t *testing.T) {
	// 当前环境缺失项返回非零；齐全时返回零。两种都合法，只保证不 panic。
	code := runDoctor(false)
	if code != 0 && code != 1 {
		t.Fatalf("unexpected exit code %d", code)
	}
}

// TestProbeModuleSource 验证 doctor 能正确描述 prism 模块来源。
func TestProbeModuleSource(t *testing.T) {
	isolateConfig(t)

	// 未配置 → 默认 GitHub
	out, err := probeModuleSource()
	if err != nil {
		t.Fatalf("默认不应报错: %v", err)
	}
	if !strings.Contains(out, "GitHub") {
		t.Fatalf("默认应说明 GitHub，得到 %q", out)
	}

	// 本地目录存在且含 go.mod → 正常
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveProxy(dir); err != nil {
		t.Fatal(err)
	}
	out, err = probeModuleSource()
	if err != nil || !strings.Contains(out, dir) {
		t.Fatalf("本地目录应可用，得到 %q err=%v", out, err)
	}

	// 本地目录缺 go.mod → 报错但不 panic
	empty := t.TempDir()
	if err := saveProxy(empty); err != nil {
		t.Fatal(err)
	}
	if _, err := probeModuleSource(); err == nil {
		t.Fatal("缺少 go.mod 应报错")
	}

	// 不可达地址 → 报错
	if err := saveProxy("http://127.0.0.1:1"); err != nil {
		t.Fatal(err)
	}
	if _, err := probeModuleSource(); err == nil {
		t.Fatal("不可达代理应报错")
	}
}

// TestVersionFloors 验证版本下限比较：达到或高于下限通过，低于下限报错。
func TestVersionFloors(t *testing.T) {
	cases := []struct {
		raw, min string
		ok       bool
	}{
		{"go version go1.21.5 linux/amd64", "1.21", true},
		{"go version go1.25.1 linux/amd64", "1.21", true},
		{"go version go1.20.9 linux/amd64", "1.21", false},
		// 实测下限：--go_opt 自 protoc 3.3 引入，3.2 及以下报 Unknown flag
		{"libprotoc 3.3.0", "3.3", true},
		{"libprotoc 3.19.4", "3.3", true},
		{"libprotoc 3.21.12", "3.3", true},
		{"libprotoc 4.25.0", "3.3", true},
		{"libprotoc 3.2.0", "3.3", false},
		{"libprotoc 3.1.0", "3.3", false},
		{"protoc-gen-go v1.31.0", "v1.31.0", true},
		{"protoc-gen-go v1.36.11", "v1.31.0", true},
		{"protoc-gen-go v1.30.0", "v1.31.0", false},
	}
	for _, c := range cases {
		err := checkVersionAtLeast(c.raw, c.min, "tool")
		if c.ok && err != nil {
			t.Fatalf("%q >= %q 应通过，得到 %v", c.raw, c.min, err)
		}
		if !c.ok && err == nil {
			t.Fatalf("%q < %q 应报错", c.raw, c.min)
		}
	}

	// 无法解析的版本串不误伤
	if err := checkVersionAtLeast("devel", "1.21", "tool"); err != nil {
		t.Fatalf("无法解析的版本不应报错: %v", err)
	}
}
