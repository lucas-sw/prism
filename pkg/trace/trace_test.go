package trace

import (
	"context"
	"strings"
	"testing"
)

// TestNewFormat：trace id 必须是 32 位十六进制，且每次不同。
func TestNewFormat(t *testing.T) {
	a, b := New(), New()
	if len(a) != 32 {
		t.Fatalf("len=%d, want 32", len(a))
	}
	if strings.Trim(a, "0123456789abcdef") != "" {
		t.Fatalf("非十六进制: %q", a)
	}
	if a == b {
		t.Fatal("两次生成不应相同")
	}
}

// TestWithFrom：放进上下文后能取回；空 id 不写入。
func TestWithFrom(t *testing.T) {
	ctx := With(context.Background(), "abc")
	if got := From(ctx); got != "abc" {
		t.Fatalf("From=%q", got)
	}
	if got := From(With(context.Background(), " ")); got != "" {
		t.Fatalf("空 id 不应写入, got %q", got)
	}
	if got := From(nil); got != "" {
		t.Fatalf("nil ctx 应返回空, got %q", got)
	}
}

// TestEnsure：没有就新建，已有就沿用。
func TestEnsure(t *testing.T) {
	ctx, id := Ensure(context.Background())
	if id == "" || From(ctx) != id {
		t.Fatalf("Ensure 未写入: id=%q ctx=%q", id, From(ctx))
	}
	ctx2, id2 := Ensure(ctx)
	if id2 != id || ctx2 != ctx {
		t.Fatalf("已有 trace 时不应重建: %q -> %q", id, id2)
	}
}
