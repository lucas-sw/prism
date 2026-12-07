package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfig 在临时目录里创建 config/ 与所需的 proto 文件。
func writeConfig(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	cfgDir := filepath.Join(root, "config")
	if err := os.MkdirAll(cfgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for name, content := range files {
		path := filepath.Join(cfgDir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return cfgDir
}

const validProto = `syntax = "proto3";
package demo;
option go_package = "example.com/demo/protocol/demo;demopb";
message LoginReq { string client_id = 1; }
message LoginAns { bool ok = 1; }
`

// TestLoadAppSpecsBasic 验证基本解析：proto 相对路径、group、type。
func TestLoadAppSpecsBasic(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto": validProto,
		"gw.server.prism.toml": `
proto = "demo.proto"
app   = "gateway"
type  = "server"
port  = 19400

[[group]]
name = "session"

[[group]]
name = "telemetry"
`,
	})

	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 {
		t.Fatalf("期望 1 份契约，得到 %d", len(specs))
	}
	s := specs[0]
	if s.App != "gateway" || s.Type != "server" || s.Port != 19400 {
		t.Fatalf("解析结果不符: %+v", s)
	}
	if !filepath.IsAbs(s.Proto) || !strings.HasSuffix(s.Proto, "demo.proto") {
		t.Fatalf("proto 应解析为绝对路径，得到 %q", s.Proto)
	}
	if len(s.Groups) != 2 || s.Groups[0] != "session" || s.Groups[1] != "telemetry" {
		t.Fatalf("group 解析不符: %v", s.Groups)
	}
}

// TestValidateTypeAndPortUniqueness 验证 (type, port) 全局唯一。
func TestValidateTypeAndPortUniqueness(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"a.server.prism.toml": "proto=\"demo.proto\"\napp=\"a\"\ntype=\"server\"\nport=19400\n[[group]]\nname=\"session\"\n",
		"b.server.prism.toml": "proto=\"demo.proto\"\napp=\"b\"\ntype=\"server\"\nport=19400\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	err = validateAppSpecs(specs)
	if err == nil || !strings.Contains(err.Error(), "conflict") {
		t.Fatalf("同 type 同 port 应报冲突，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "19400") {
		t.Fatalf("错误应指出冲突的端口: %v", err)
	}
}

// TestValidateDifferentTypeSamePort 验证不同 type 可以共用端口。
func TestValidateDifferentTypeSamePort(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"s.server.prism.toml": "proto=\"demo.proto\"\napp=\"srv\"\ntype=\"server\"\nport=19400\n[[group]]\nname=\"session\"\n",
		"c.client.prism.toml": "proto=\"demo.proto\"\napp=\"cli\"\ntype=\"client\"\nport=19400\ntarget=\"srv\"\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := validateAppSpecs(specs); err != nil {
		t.Fatalf("不同 type 同 port 应通过，得到 %v", err)
	}
}

// TestValidateAppNameUniqueness 验证 app 名唯一。
func TestValidateAppNameUniqueness(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"a.server.prism.toml": "proto=\"demo.proto\"\napp=\"same\"\ntype=\"server\"\nport=19400\n[[group]]\nname=\"session\"\n",
		"b.client.prism.toml": "proto=\"demo.proto\"\napp=\"same\"\ntype=\"client\"\nport=19500\ntarget=\"same\"\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	err = validateAppSpecs(specs)
	if err == nil || !strings.Contains(err.Error(), "app 名重复") {
		t.Fatalf("app 名重复应报错，得到 %v", err)
	}
}

// TestValidateMissingProto 验证 proto 文件不存在时报错。
func TestValidateMissingProto(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"a.server.prism.toml": "proto=\"nope.proto\"\napp=\"a\"\ntype=\"server\"\nport=19400\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	err = validateAppSpecs(specs)
	if err == nil || !strings.Contains(err.Error(), "proto 指向的文件不存在") {
		t.Fatalf("proto 缺失应报错，得到 %v", err)
	}
}

// TestValidateClientTarget 验证 client 的 target 必须指向已声明的 server。
func TestValidateClientTarget(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"c.client.prism.toml": "proto=\"demo.proto\"\napp=\"cli\"\ntype=\"client\"\nport=19400\ntarget=\"ghost\"\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	err = validateAppSpecs(specs)
	if err == nil || !strings.Contains(err.Error(), "未在任何契约中声明") {
		t.Fatalf("target 不存在应报错，得到 %v", err)
	}
}

// TestValidateDependsCycle 验证依赖成环被检出并给出环链。
func TestValidateDependsCycle(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"a.server.prism.toml": "proto=\"demo.proto\"\napp=\"a\"\ntype=\"server\"\nport=19400\ndepends=[\"b\"]\n[[group]]\nname=\"session\"\n",
		"b.server.prism.toml": "proto=\"demo.proto\"\napp=\"b\"\ntype=\"server\"\nport=19401\ndepends=[\"a\"]\n[[group]]\nname=\"session\"\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	err = validateAppSpecs(specs)
	if err == nil || !strings.Contains(err.Error(), "循环依赖") {
		t.Fatalf("成环应报错，得到 %v", err)
	}
	if !strings.Contains(err.Error(), "->") {
		t.Fatalf("错误应给出环链: %v", err)
	}
}

// TestOrderApps 验证拓扑排序：被依赖者先启动。
func TestOrderApps(t *testing.T) {
	specs := []appSpec{
		{App: "edge", Depends: []string{"core"}},
		{App: "core", Depends: nil},
		{App: "ui", Depends: []string{"core", "edge"}},
	}
	order, err := orderApps(specs)
	if err != nil {
		t.Fatal(err)
	}
	pos := map[string]int{}
	for i, a := range order {
		pos[a] = i
	}
	if pos["core"] > pos["edge"] {
		t.Fatalf("core 应先于 edge 启动，顺序 %v", order)
	}
	if pos["edge"] > pos["ui"] {
		t.Fatalf("edge 应先于 ui 启动，顺序 %v", order)
	}
}

// TestValidateUnknownKey 验证未知键报错。
func TestValidateUnknownKey(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"a.server.prism.toml": "proto=\"demo.proto\"\napp=\"a\"\ntype=\"server\"\nport=19400\npost=1\n[[group]]\nname=\"session\"\n",
	})
	_, err := loadAppSpecs(cfgDir)
	if err == nil || !strings.Contains(err.Error(), "未知键") {
		t.Fatalf("未知键应报错，得到 %v", err)
	}
}

// TestGroupInferredFromProto 验证未写 [[group]] 时按 proto 文件名推导。
func TestGroupInferredFromProto(t *testing.T) {
	cfgDir := writeConfig(t, map[string]string{
		"demo.proto":          validProto,
		"a.server.prism.toml": "proto=\"demo.proto\"\napp=\"a\"\ntype=\"server\"\nport=19400\n",
	})
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		t.Fatal(err)
	}
	if len(specs) != 1 || len(specs[0].Groups) != 1 || specs[0].Groups[0] != "demo" {
		t.Fatalf("应从 proto 文件名推导出 group=demo，得到 %+v", specs[0].Groups)
	}
	if err := validateAppSpecs(specs); err != nil {
		t.Fatalf("推导出 group 后应通过校验，得到 %v", err)
	}
}
