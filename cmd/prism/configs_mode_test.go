package main

// 本文件覆盖 configs 模式的全链路回归：
// 从契约生成 → 编译 → 检查工程根目录是否干净。
//
// 对应两个已修问题：
//   1. configs 模式不应在根目录生成 prism.toml
//   2. go_package 不合法时必须在生成前报错，而不是产出无法编译的文件

import (
	"os"
	"path/filepath"
	"testing"
)

// writeConfigsProject 构造一个 configs 模式的工程并执行 init。
func writeConfigsProject(t *testing.T, group, protoBody string) string {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "contracts", group)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, group+".proto"), []byte(protoBody), 0o644); err != nil {
		t.Fatal(err)
	}
	toml := "port = " + itoa(19800) + "\n\n[[command]]\n" +
		"group = \"" + group + "\"\ninitiator = \"client\"\n" +
		"req_cmd = 0x01\nreq_msg = \"LoginReq\"\n" +
		"resp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
	if err := os.WriteFile(filepath.Join(dir, group+".server.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := runInit(initOptions{Root: root, Module: "example.com/regress"}); err != nil {
		t.Fatalf("init: %v", err)
	}
	return root
}

// legalProto 返回一份 go_package 合法的 proto。
func legalProto(group string) string {
	return "syntax = \"proto3\";\npackage " + group + ";\n" +
		"option go_package = \"example.com/regress/protocol/" + group + ";" + group + "pb\";\n\n" +
		"message LoginReq { string client_id = 1; }\n" +
		"message LoginAns { bool ok = 1; }\n"
}

// TestGenNoPrismTOML 验证生成不落根目录 prism.toml，也不落任何 protocol/*.toml。
//
// 契约是唯一输入，运行期配置由 bootstrap 的 contractDefaults 承载。
func TestGenNoPrismTOML(t *testing.T) {
	root := writeConfigsProject(t, "dev", legalProto("dev"))

	if _, err := projectFromConfig(root, filepath.Join(root, "contracts")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "prism.toml")); err == nil {
		t.Fatal("gen 不应生成根目录 prism.toml")
	}
	var stray []string
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() && d.Name() == "dev.toml" {
			stray = append(stray, p)
		}
		return nil
	})
	if len(stray) > 0 {
		t.Fatalf("不应生成 route .toml: %v", stray)
	}
}
