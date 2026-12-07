package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeProject 在临时目录构造一个最小工程。
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readFileT(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// TestScaffoldInit 验证 init 产物与「不预生成空抽屉」。
func TestScaffoldInit(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{
		"go.mod", "main.go",
		"internal/common/consts.go", "internal/common/vars.go",
		"internal/common/errors.go", "internal/common/utils.go",
	} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少 %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "internal/gen")); err == nil {
		t.Fatal("init 不应预生成 internal/gen")
	}
	mainSrc := readFileT(t, filepath.Join(root, "main.go"))
	if !strings.Contains(mainSrc, `"example.com/demo/internal/gen/app"`) {
		t.Fatalf("main.go 应引用 internal/gen/app: %s", mainSrc)
	}
}

// TestScaffoldAddServer 验证普通服务生成 app.go / controller.go / proto。
func TestScaffoldAddServer(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, "127.0.0.1:19100", ""); err != nil {
		t.Fatal(err)
	}
	// add 只产出契约与装配壳；controller/<group>/ 与 service/<group>/ 由 gen 生成。
	for _, f := range []string{
		"apps/ceis/proto/ceis.proto", "apps/ceis/proto/ceis.toml", "apps/ceis/app.go",
	} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少 %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "apps/ceis/controller/controller.go")); err == nil {
		t.Fatal("不应再生成旧的单文件 controller.go")
	}
	protoSrc := readFileT(t, filepath.Join(root, "apps/ceis/proto/ceis.proto"))
	if !strings.Contains(protoSrc, `option go_package = "example.com/demo/apps/ceis/proto;ceispb"`) {
		t.Fatalf("go_package 不符: %s", protoSrc)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/ceis/api")); err == nil {
		t.Fatal("不应预生成空 api/ 目录")
	}
	appSrc := readFileT(t, filepath.Join(root, "apps/ceis/app.go"))
	if strings.Count(appSrc, "\n") > 40 {
		t.Fatalf("app.go 应保持极薄装配壳: %d 行", strings.Count(appSrc, "\n"))
	}
}

// TestScaffoldAddDerived 验证派生实例只生成 app.go/controller。
func TestScaffoldAddDerived(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "cloud", "client", false, "127.0.0.1:19200", ""); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "cloud_backup", "client", false, "127.0.0.1:19201", "cloud"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps/cloud_backup/proto")); err == nil {
		t.Fatal("派生服务不应创建 proto/")
	}
	if _, err := os.Stat(filepath.Join(root, "apps/cloud_backup/controller/controller.go")); err == nil {
		t.Fatal("派生服务不应生成旧的单文件 controller.go")
	}
	tomlAll := readFileT(t, filepath.Join(root, "prism.toml"))
	if !strings.Contains(tomlAll, "[services.cloud_backup]") || !strings.Contains(tomlAll, `proto = "cloud"`) {
		t.Fatalf("prism.toml 缺少派生配置: %s", tomlAll)
	}
}

// TestEnsurePrismTOMLUsesContractAddr 验证 prism add --addr 的地址会写入
// 根 prism.toml 的运行期配置，而不是被静默丢弃成默认 19000。
func TestEnsurePrismTOMLUsesContractAddr(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo", false); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", false, "127.0.0.1:19100", ""); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "cloud", "client", false, "127.0.0.1:19200", ""); err != nil {
		t.Fatal(err)
	}

	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := ensurePrismTOML(proj); err != nil {
		t.Fatal(err)
	}

	all := readFileT(t, filepath.Join(root, "prism.toml"))
	if !strings.Contains(all, `listen = "127.0.0.1:19100"`) {
		t.Fatalf("server 未沿用契约 addr（期望 19100）:\n%s", all)
	}
	if !strings.Contains(all, `dial = "127.0.0.1:19200"`) {
		t.Fatalf("client 未沿用契约 addr（期望 19200）:\n%s", all)
	}
	if strings.Contains(all, "127.0.0.1:19000") {
		t.Fatalf("不应再出现写死的默认端口 19000:\n%s", all)
	}
}
