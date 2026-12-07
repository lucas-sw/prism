package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeInitFixture 构造一个含 configs 的工程目录。
func writeInitFixture(t *testing.T, groups ...string) string {
	t.Helper()
	root := t.TempDir()

	for i, g := range groups {
		dir := filepath.Join(root, "configs", g)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		proto := "syntax = \"proto3\";\npackage " + g + ";\n" +
			"option go_package = \"example.com/x/protocol/" + g + ";" + g + "pb\";\n" +
			"message LoginReq { string client_id = 1; }\n" +
			"message LoginAns { bool ok = 1; }\n"
		if err := os.WriteFile(filepath.Join(dir, g+".proto"), []byte(proto), 0o644); err != nil {
			t.Fatal(err)
		}
		toml := "port = " + itoa(19600+i) + "\n\n" +
			"[[command]]\ngroup = \"" + g + "\"\ninitiator = \"client\"\n" +
			"req_cmd = 0x01\nreq_msg = \"LoginReq\"\n" +
			"resp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
		if err := os.WriteFile(filepath.Join(dir, g+".server.toml"), []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// TestRunInitFromConfigs 验证从已有 configs 生成工程骨架。
func TestRunInitFromConfigs(t *testing.T) {
	root := writeInitFixture(t, "device")

	err := runInit(initOptions{Root: root, Module: "example.com/demo"})
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}

	// prism.toml 由 prism gen 按需创建，init 不再生成空骨架。
	for _, f := range []string{"go.mod", "main.go"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("缺少 %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "prism.toml")); err == nil {
		t.Error("init 不应生成 prism.toml（由 gen 按需创建）")
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "module example.com/demo") {
		t.Errorf("go.mod 模块路径不符: %s", string(data))
	}
}

// TestRunInitNoConfigs 验证 configs 不存在时报错且给出 Hint。
func TestRunInitNoConfigs(t *testing.T) {
	root := t.TempDir()
	err := runInit(initOptions{Root: root, Module: "example.com/x"})
	if err == nil {
		t.Fatal("缺 configs 应报错")
	}
	assertFormat(t, err, "[init:configs]", "configs/<group>/")
}

// TestRunInitEmptyConfigs 验证 configs 为空时报错。
func TestRunInitEmptyConfigs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	err := runInit(initOptions{Root: root, Module: "example.com/x"})
	if err == nil {
		t.Fatal("空 configs 应报错")
	}
	assertFormat(t, err, "[init:contracts]", "")
}

// TestRunInitMissingProto 验证 proto 缺失时报错，且不残留 go.mod。
func TestRunInitMissingProto(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "configs", "dev")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "port = 19600\n\n[[command]]\ngroup = \"dev\"\ninitiator = \"client\"\n" +
		"req_cmd = 0x01\nreq_msg = \"LoginReq\"\nresp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
	if err := os.WriteFile(filepath.Join(dir, "dev.server.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runInit(initOptions{Root: root, Module: "example.com/x"})
	if err == nil {
		t.Fatal("proto 缺失应报错")
	}
	// 校验必须在写文件之前完成
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		t.Error("失败后不应残留 go.mod")
	}
}

// TestRunInitSingleTOML 验证 -toml 只解析指定文件，忽略其他坏文件。
func TestRunInitSingleTOML(t *testing.T) {
	root := writeInitFixture(t, "a", "b")
	// 把 b 的 toml 写坏
	bad := filepath.Join(root, "configs", "b", "b.server.toml")
	if err := os.WriteFile(bad, []byte("this is not toml <<<"), 0o644); err != nil {
		t.Fatal(err)
	}

	err := runInit(initOptions{
		Root:   root,
		Module: "example.com/x",
		TOML:   filepath.Join("configs", "a", "a.server.toml"),
	})
	if err != nil {
		t.Fatalf("指定单个 toml 时不应受其他文件影响: %v", err)
	}
}

// TestRunInitModuleFromDir 验证未给 module 时取目录名。
func TestRunInitModuleFromDir(t *testing.T) {
	root := writeInitFixture(t, "dev")
	if err := runInit(initOptions{Root: root}); err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "go.mod"))
	want := "module " + filepath.Base(root)
	if !strings.Contains(string(data), want) {
		t.Errorf("应使用目录名作为模块路径，期望含 %q，得到 %s", want, string(data))
	}
}

// assertFormat 校验错误统一格式：[prism/<layer>:<reason>] ... -> Hint: ...
func assertFormat(t *testing.T, err error, prefix, contains string) {
	t.Helper()
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		t.Errorf("错误应以 %q 开头，得到 %q", prefix, msg)
	}
	if contains != "" && !strings.Contains(msg, contains) {
		t.Errorf("错误应包含 %q，得到 %q", contains, msg)
	}
	if !strings.Contains(msg, "-> Hint:") {
		t.Errorf("错误应包含 Hint，得到 %q", msg)
	}
}
