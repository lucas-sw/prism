package main

import (
	"os"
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
	proj := demoProject(root)
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeNamespace(proj, apiSet); err != nil {
		t.Fatal(err)
	}

	prismGo := readFileT(t, filepath.Join(root, "apps/ceis/internal/gen/p/prism.go"))
	// 自身 API 由 bootstrap 持有 impler，门面不暴露（避免自引用循环）；
	// 其他 app 声明的接口才进入门面。
	if strings.Contains(prismGo, "API ") {
		t.Fatalf("门面不应暴露自身 API 字段:\n%s", prismGo)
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

	runGo := readFileT(t, filepath.Join(root, "apps/ceis/internal/bootstrap/run.go"))
	if !strings.Contains(runGo, "genp.Ceis") {
		t.Fatalf("bootstrap 应通过门面注入本 app 句柄:\n%s", runGo)
	}
	if strings.Contains(runGo, `Framing: "cmd16"`) {
		t.Fatal("生成代码不应写死 framing")
	}
	if !strings.Contains(runGo, `"example.com/demo/apps/ceis/internal/gen/p"`) {
		t.Fatal("run.go 应引用本 app 的门面 internal/gen/p")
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
	proj := demoProject(root)
	apiSet, _ := detectCrossServiceAPIs(proj)
	if err := writeNamespace(proj, apiSet); err != nil {
		t.Fatal(err)
	}
	if err := ensureScaffold(proj); err != nil {
		t.Fatal(err)
	}
	if err := writeCommon(proj); err != nil {
		t.Fatal(err)
	}

	// 首次生成物快照
	snap := map[string]string{}
	for _, f := range []string{
		"apps/ceis/internal/gen/p/prism.go", "apps/ceis/internal/bootstrap/run.go",
		"internal/common/consts.go", "apps/ceis/internal/app.go",
	} {
		snap[f] = readFileT(t, filepath.Join(root, f))
	}

	// 模拟用户改 app.go：ensureScaffold 不得覆盖。
	appPath := filepath.Join(root, "apps/ceis/internal/app.go")
	if err := os.WriteFile(appPath, []byte(snap["apps/ceis/internal/app.go"]+"\n// 用户自定义\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	proj2 := demoProject(root)
	apiSet2, _ := detectCrossServiceAPIs(proj2)
	if err := writeNamespace(proj2, apiSet2); err != nil {
		t.Fatal(err)
	}
	if err := ensureScaffold(proj2); err != nil {
		t.Fatal(err)
	}

	// 本测试只覆盖 ensureScaffold + writeNamespace 的幂等性，不涉及四层生成。
	for _, f := range []string{"apps/ceis/internal/gen/p/prism.go", "apps/ceis/internal/bootstrap/run.go", "internal/common/consts.go"} {
		if got := readFileT(t, filepath.Join(root, f)); got != snap[f] {
			t.Fatalf("%s 生成不稳定", f)
		}
	}
	if got := readFileT(t, appPath); !strings.Contains(got, "用户自定义") {
		t.Fatal("ensureScaffold 覆盖了用户文件")
	}
}

// demoProject 构造一个等价的 Project（configs 模式下由契约推导出的形态）。
func demoProject(root string) *Project {
	return &Project{
		Root:        root,
		Module:      "example.com/demo",
		ConfigsMode: true,
		Protos: []Proto{
			{Name: "ceis", ProtoDir: filepath.Join(root, "protocol", "ceis"), PkgName: "ceispb", Role: "server"},
		},
		Services: []Service{
			{Name: "ceis", Proto: "ceis", Role: "server", AppDir: "apps/ceis", Cache: true},
		},
	}
}
