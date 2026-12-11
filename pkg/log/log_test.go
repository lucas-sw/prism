package log

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/trace"
)

// capture 是一个收集记录的内存 Sink。
type capture struct{ recs []Record }

func (c *capture) Write(r Record) { c.recs = append(c.recs, r) }

// TestBuilderFields：Builder 收集的字段、耗时、错误、trace 都进 Record。
func TestBuilderFields(t *testing.T) {
	c := &capture{}
	l := New("dev_server", WithSink(c), WithCaller(false))
	ctx := trace.With(context.Background(), "tid-1")

	l.Ctx(ctx).Info("report").Str("device", "aa").Int("n", 3).Dur(5 * time.Millisecond).Err(errors.New("boom")).Send()

	if len(c.recs) != 1 {
		t.Fatalf("记录数=%d", len(c.recs))
	}
	r := c.recs[0]
	if r.Level != Info || r.Message != "report" || r.TraceID != "tid-1" {
		t.Fatalf("基础字段错误: %+v", r)
	}
	if r.Service != "dev_server" || r.Group != "dev_server" {
		t.Fatalf("service/group 错误: %+v", r)
	}
	if r.Duration != 5*time.Millisecond || r.Err == nil {
		t.Fatalf("dur/err 未记录: %+v", r)
	}
	if v, ok := r.Get("device"); !ok || v != "aa" {
		t.Fatalf("device 字段丢失: %v", r.Fields)
	}
}

// TestLevelFilter：低于阈值的日志不进入 Sink。
func TestLevelFilter(t *testing.T) {
	c := &capture{}
	l := New("svc", WithSink(c), WithLevel(Warn))
	l.Debug("d").Send()
	l.Info("i").Send()
	l.Warn("w").Send()
	if len(c.recs) != 1 || c.recs[0].Level != Warn {
		t.Fatalf("过滤错误: %+v", c.recs)
	}
}

// TestCaller：默认记录调用点，关闭后为空。
func TestCaller(t *testing.T) {
	c := &capture{}
	New("svc", WithSink(c)).Info("x").Send()
	if !strings.Contains(c.recs[0].Caller, "log_test.go:") {
		t.Fatalf("caller=%q", c.recs[0].Caller)
	}

	c2 := &capture{}
	New("svc", WithSink(c2), WithCaller(false)).Info("x").Send()
	if c2.recs[0].Caller != "" {
		t.Fatalf("应关闭 caller, got %q", c2.recs[0].Caller)
	}
}

// TestTextSink：单行、含级别/服务/trace/字段。
func TestTextSink(t *testing.T) {
	var buf bytes.Buffer
	l := New("dev_server", WithSink(NewTextSink(&buf, TextOptions{Color: ColorNever})), WithCaller(false))
	ctx := trace.With(context.Background(), "abc123")
	l.Ctx(ctx).Warn("slow query").Str("sql", "select 1").Dur(2 * time.Millisecond).Send()

	line := buf.String()
	for _, want := range []string{"WARN", "[dev_server]", "trace=abc123", "slow query", `sql="select 1"`, "dur=2ms"} {
		if !strings.Contains(line, want) {
			t.Fatalf("缺少 %q:\n%s", want, line)
		}
	}
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("应为单行:\n%s", line)
	}
}

// TestTextSinkColor：ColorAlways 输出 ANSI，ColorNever 不输出。
func TestTextSinkColor(t *testing.T) {
	var plain, colored bytes.Buffer
	New("s", WithSink(NewTextSink(&plain, TextOptions{Color: ColorNever})), WithCaller(false)).Error("e").Send()
	New("s", WithSink(NewTextSink(&colored, TextOptions{Color: ColorAlways})), WithCaller(false)).Error("e").Send()
	if strings.Contains(plain.String(), "\x1b[") {
		t.Fatal("ColorNever 不应有着色")
	}
	if !strings.Contains(colored.String(), "\x1b[31m") {
		t.Fatalf("ERROR 应为红色: %q", colored.String())
	}
}

// TestJSONSink：结构化输出包含保留字段与业务字段。
func TestJSONSink(t *testing.T) {
	var buf bytes.Buffer
	l := New("svc", WithSink(NewJSONSink(&buf)), WithCaller(false))
	l.Info("hi").Str("k", "v").Int("n", 1).Dur(time.Millisecond).Send()

	var m map[string]any
	if err := json.Unmarshal(buf.Bytes(), &m); err != nil {
		t.Fatalf("非 JSON: %v\n%s", err, buf.String())
	}
	for _, k := range []string{"time", "level", "service", "msg", "k", "n", "dur_ms"} {
		if _, ok := m[k]; !ok {
			t.Fatalf("缺少键 %q: %v", k, m)
		}
	}
}

// TestLevelStyles：不同级别用不同版式。
func TestLevelStyles(t *testing.T) {
	render := func(lv Level) string {
		var buf bytes.Buffer
		l := New("svc", WithSink(NewTextSink(&buf, TextOptions{Color: ColorNever})), WithLevel(Debug), WithCaller(false))
		l.At(lv).Msg("hello").Str("k", "v").Send()
		return buf.String()
	}

	debug := render(Debug)
	if strings.Contains(debug, "2026-") {
		t.Fatalf("DEBUG 应使用短时间戳: %q", debug)
	}

	warn := render(Warn)
	if !strings.Contains(warn, "WARN  ! ") {
		t.Fatalf("WARN 应有感叹标记: %q", warn)
	}

	errLine := render(Error)
	if strings.Count(errLine, "\n") != 2 {
		t.Fatalf("ERROR 应为「标题行 + 明细行」两行: %q", errLine)
	}
	if !strings.Contains(errLine, "    k=v") {
		t.Fatalf("ERROR 明细应缩进: %q", errLine)
	}

	fatal := render(Fatal)
	if !strings.Contains(fatal, "╔") || !strings.Contains(fatal, "╚") {
		t.Fatalf("FATAL 应带方框: %q", fatal)
	}
}

// TestCompactMode：Compact 把 ERROR 也压成单行。
func TestCompactMode(t *testing.T) {
	var buf bytes.Buffer
	l := New("svc", WithSink(NewTextSink(&buf, TextOptions{Color: ColorNever, Compact: true})), WithLevel(Debug), WithCaller(false))
	l.Error("boom").Str("k", "v").Send()
	if strings.Count(buf.String(), "\n") != 1 {
		t.Fatalf("Compact 模式应单行: %q", buf.String())
	}
}

// TestContextInjector：Ctx 时自动展开上下文里的字段。
func TestContextInjector(t *testing.T) {
	type ctxKey struct{}
	c := &capture{}
	l := New("svc", WithSink(c), WithCaller(false), WithContextInjector(func(ctx context.Context) []Field {
		if v, ok := ctx.Value(ctxKey{}).(string); ok {
			return []Field{Str("device", v)}
		}
		return nil
	}))
	l.Ctx(context.WithValue(context.Background(), ctxKey{}, "aa:bb")).Info("x").Send()

	v, ok := c.recs[0].Get("device")
	if !ok || v != "aa:bb" {
		t.Fatalf("上下文字段未注入: %v", c.recs[0].Fields)
	}
}

// TestMain 接管 Fatal 的退出，避免测试进程被杀。
func TestMain(m *testing.M) {
	exitFunc = func(int) {}
	os.Exit(m.Run())
}
