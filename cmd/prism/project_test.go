package main

import "testing"

// TestDiscoverSingle 验证单服务发现与包名推导。
func TestDiscoverSingle(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n[cache]\nenabled=true\n",
		"prism.toml":                 "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if proj.Module != "example.com/demo" || len(proj.Protos) != 1 {
		t.Fatalf("proj = %+v", proj)
	}
	if proj.Protos[0].PkgName != "ceispb" {
		t.Fatalf("pkg = %q", proj.Protos[0].PkgName)
	}
	if len(proj.Services) != 1 || !proj.Services[0].Cache || proj.Services[0].Role != "server" {
		t.Fatalf("services = %+v", proj.Services)
	}
	if proj.Services[0].SvcVar() != "SvcCeis" || proj.Services[0].HandleType() != "CeisHandle" {
		t.Fatalf("命名不符: %+v", proj.Services[0])
	}
}

// TestDiscoverDerived 验证同协议派生实例。
func TestDiscoverDerived(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                       "module example.com/demo\n\ngo 1.21\n",
		"apps/cloud/proto/cloud.proto": "x",
		"apps/cloud/proto/cloud.toml":  "[prism]\nroles=[\"client\"]\n[service]\nrole=\"client\"\n",
		"prism.toml": `[services.cloud]
dial = "127.0.0.1:19200"

[services.cloud_backup]
proto = "cloud"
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
	if proj.Services[0].Name != "cloud" || proj.Services[1].Name != "cloud_backup" {
		t.Fatalf("顺序或名称不符: %+v", proj.Services)
	}
	if proj.Services[1].Proto != "cloud" || proj.Services[1].SvcVar() != "SvcCloudBackup" {
		t.Fatalf("派生服务不符: %+v", proj.Services[1])
	}
}

// TestDetectCrossServiceAPIs 验证只识别 apps/<svc>/api 下的 type API interface。
func TestDetectCrossServiceAPIs(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
		"apps/ogcp/proto/ogcp.proto": "x",
		"apps/ogcp/proto/ogcp.toml":  "[prism]\nroles=[\"client\"]\n[service]\nrole=\"client\"\n",
		"apps/ceis/api/api.go":       "package api\n\ntype API interface{ Ping() error }\n",
		"apps/ogcp/api/comment.go":   "package api\n\n// 只有注释，没有 type API\n",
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
	if !apiSet["ceis"] {
		t.Fatal("应识别 ceis 的 API 接口")
	}
	if apiSet["ogcp"] {
		t.Fatal("未声明 API 的服务不应有 API 字段")
	}
}
