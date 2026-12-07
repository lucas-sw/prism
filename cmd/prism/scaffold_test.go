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
