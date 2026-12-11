package codegen_test

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/lucas-sw/prism/internal/generate/codegen"
)

// parse 断言源码语法合法。
func parse(t *testing.T, src []byte) {
	t.Helper()
	if _, err := parser.ParseFile(token.NewFileSet(), "gen.go", src, parser.AllErrors); err != nil {
		t.Fatalf("生成的代码语法非法: %v\n%s", err, src)
	}
}

// TestUseDedupAndSort 验证同一 import 重复登记只出现一次且自动排序。
func TestUseDedupAndSort(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	pb := g.Use("example.com/demo/app/pb")
	again := g.Use("example.com/demo/app/pb")
	if pb != again {
		t.Fatalf("重复 Use 应返回同一别名: %q vs %q", pb, again)
	}
	g.Use("context")
	g.Use("fmt")
	src, err := g.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	parse(t, src)
	if strings.Count(string(src), `"example.com/demo/app/pb"`) != 1 {
		t.Fatalf("import 未去重:\n%s", src)
	}
	// 标准库在第三方之前。
	if strings.Index(string(src), `"context"`) > strings.Index(string(src), `"example.com`) {
		t.Fatalf("标准库应排在前面:\n%s", src)
	}
}

// TestUseConflictAlias 验证同名不同路径的包自动加后缀。
func TestUseConflictAlias(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	a := g.Use("example.com/a/pb")
	b := g.Use("example.com/b/pb")
	if a == b {
		t.Fatalf("冲突包应得到不同别名: %q == %q", a, b)
	}
	g.L("var _ = %s.NewMessage", a)
	g.L("var _ = %s.NewMessage", b)
	parse(t, mustBytes(t, g))
}

// TestUseDashPath 验证含 '-' 的包名被清洗成合法标识符。
func TestUseDashPath(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	alias := g.Use("example.com/go-spew-util")
	if strings.Contains(alias, "-") {
		t.Fatalf("别名不应含 '-': %q", alias)
	}
	g.L("var _ = %s.Value", alias)
	parse(t, mustBytes(t, g))
}

// TestUseVersionedPath 验证 /vN 路径取父目录名。
func TestUseVersionedPath(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	alias := g.Use("example.com/lib/v2")
	if alias == "v2" {
		t.Fatalf("版本化路径应取父目录名，得到 %q", alias)
	}
	g.L("var _ = %s.New", alias)
	parse(t, mustBytes(t, g))
}

// TestInvalidSyntaxRejected 验证门禁：语法错误必须被 go/format.Source 拦住。
func TestInvalidSyntaxRejected(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	g.L("func broken( {")
	if _, err := g.Bytes(); err == nil {
		t.Fatal("非法语法应返回错误")
	} else if !strings.Contains(err.Error(), "gofmt") {
		t.Fatalf("错误应来自 gofmt 门禁: %v", err)
	}
}

// TestBytesIsFormatted 验证输出已 gofmt。
func TestBytesIsFormatted(t *testing.T) {
	g := codegen.NewGoFile("demo", "")
	g.L("var   x   int")
	src := mustBytes(t, g)
	if !strings.Contains(string(src), "var x int") {
		t.Fatalf("输出未格式化:\n%s", src)
	}
}

func mustBytes(t *testing.T, g *codegen.GoFile) []byte {
	t.Helper()
	src, err := g.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	return src
}
