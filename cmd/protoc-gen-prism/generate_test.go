package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const fixtureProto = `syntax = "proto3";
package fixture;
option go_package = "example.com/fixture/internal/pb/fixture;fixture";

message LoginReq { string device_sn = 1; }
message LoginAns { bool ok = 1; }
message PingReq { uint32 msg_id = 1; }
message PingAns { uint32 msg_id = 1; }
message ReportReq { uint32 terminal = 1; }
`

const fixtureToml = `[prism]
roles = ["client", "server"]
framing = "cmd16"

[[command]]
group = "session"
initiator = "client"
req_cmd = 0x00
req_msg = "LoginReq"
resp_cmd = 0x80
resp_msg = "LoginAns"
bind_field = "device_sn"

[[command]]
group = "remote_cmd"
initiator = "server"
req_cmd = 0xCC
req_msg = "PingReq"
resp_cmd = 0x4C
resp_msg = "PingAns"
seq_field = "msg_id"

[[command]]
group = "telemetry"
initiator = "client"
req_cmd = 0x06
req_msg = "ReportReq"
no_reply = true
periodic = "2s"
`

// fixture 构建临时工程并返回 descriptor / toml 路径。
func fixture(t *testing.T) (desc, cfg, dir string) {
	t.Helper()
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc not available")
	}
	dir = t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "fixture.proto"), []byte(fixtureProto), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "fixture.toml"), []byte(fixtureToml), 0o644); err != nil {
		t.Fatal(err)
	}
	desc = filepath.Join(dir, "fixture.desc")
	out, err := exec.Command("protoc", "-I", dir, "-o", desc, "--include_imports", "fixture.proto").CombinedOutput()
	if err != nil {
		t.Fatalf("protoc: %v\n%s", err, out)
	}
	return desc, filepath.Join(dir, "fixture.toml"), dir
}

func TestRunGenBothRoles(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "", out, "", true, true); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{
		"gen/fixture/client/z_protocol.pb.go",
		"gen/fixture/server/z_protocol.pb.go",
		"cmd/client/main.go",
		"cmd/server/main.go",
		"handler/session/handlers.go",
		"handler/remote_cmd/handlers.go",
		"go.mod",
		"Makefile",
	} {
		if _, err := os.Stat(filepath.Join(out, p)); err != nil {
			t.Fatalf("missing %s: %v", p, err)
		}
	}

	// 资产
	schemaRaw, err := os.ReadFile(filepath.Join(out, "prism_test/z_fixture_schema.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(schemaRaw), `"commands"`) || !strings.Contains(string(schemaRaw), `"req_cmd": 0`) {
		t.Fatalf("schema content: %s", schemaRaw[:200])
	}
	if _, err := os.Stat(filepath.Join(out, "prism_test/z_fixture_default.flow.json")); err != nil {
		t.Fatal(err)
	}
	protoSrc, _ := os.ReadFile(filepath.Join(out, "gen/fixture/client/z_protocol.pb.go"))
	if !strings.Contains(string(protoSrc), "func NewMessage(cmd uint32) proto.Message") {
		t.Fatal("missing NewMessage factory")
	}

	// z_* 只读，骨架可写
	info, err := os.Stat(filepath.Join(out, "gen/fixture/client/z_protocol.pb.go"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o444 {
		t.Fatalf("z_* mode = %o, want 444", info.Mode().Perm())
	}

	// 二次生成：z_* 不变，骨架保留
	zpath := filepath.Join(out, "gen/fixture/client/z_protocol.pb.go")
	before, _ := os.ReadFile(zpath)
	skel := filepath.Join(out, "handler/session/handlers.go")
	if err := os.Chmod(skel, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skel, []byte("package handler // edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RunGen(desc, cfg, "", out, "", true, false); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(zpath)
	if string(before) != string(after) {
		t.Fatal("z_* should be stable")
	}
	kept, _ := os.ReadFile(skel)
	if !strings.Contains(string(kept), "edited") {
		t.Fatal("skeleton must not be overwritten")
	}
}

func TestRunGenRoleFilter(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "client", out, "", true, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "gen/fixture/server")); !os.IsNotExist(err) {
		t.Fatal("server side should not be generated")
	}
	if _, err := os.Stat(filepath.Join(out, "cmd/client/main.go")); err != nil {
		t.Fatal(err)
	}
	if err := RunGen(desc, cfg, "gateway", out, "", true, false); err == nil {
		t.Fatal("unknown role must fail")
	}
}

func TestRunGenBadConfig(t *testing.T) {
	desc, _, dir := fixture(t)
	cases := map[string]string{
		"unknown_key": fixtureToml + "\nunknown = 1\n",
		"bad_group":   strings.Replace(fixtureToml, `group = "session"`, `group = "scheduler"`, 1),
		"bad_msg":     strings.Replace(fixtureToml, `req_msg = "LoginReq"`, `req_msg = "Nope"`, 1),
		"bad_seq":     strings.Replace(fixtureToml, `seq_field = "msg_id"`, `seq_field = "nope"`, 1),

		"incomplete":    strings.Replace(fixtureToml, "resp_msg = \"LoginAns\"", "", 1),
		"no_roles":      "[prism]\n",
		"bad_framing":   strings.Replace(fixtureToml, `framing = "cmd16"`, `framing = "envelope"`, 1),
		"bad_initiator": strings.Replace(fixtureToml, `initiator = "client"`, `initiator = "gateway"`, 1),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			p := filepath.Join(dir, name+".toml")
			if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}
			if err := RunGen(desc, p, "", t.TempDir(), "", true, false); err == nil {
				t.Fatalf("%s: expected error", name)
			}
		})
	}
}

func TestResolveConfigDefault(t *testing.T) {
	desc, _, _ := fixture(t)
	out := t.TempDir()
	// 不传 -config 时按描述符推导；fixture 位于临时目录，cwd 下找不到 → 报错
	if err := RunGen(desc, "", "", out, "", true, false); err == nil {
		t.Fatal("expected config-not-found error from cwd")
	}
}

// 周期任务必须生成分组接口与注册器，且不再出现旧的 Send 字段。
func TestGenTasksUseGroupInterface(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "client", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}
	tasks := readFile(t, filepath.Join(out, "gen", "fixture", "client", "z_tasks.pb.go"))
	for _, want := range []string{
		"type TelemetryTasks interface {",
		"BuildReportReq(ctx context.Context) (*fixture.ReportReq, error)",
		"func RegisterTelemetryTasks(svc Service, impl TelemetryTasks) []interaction.Task {",
		"func (t *ReportReqTask) Interval() time.Duration",
		"t.impl.BuildReportReq(c.Ctx())",
		"req == nil",
	} {
		if !strings.Contains(tasks, want) {
			t.Fatalf("z_tasks 缺少 %q", want)
		}
	}
	if strings.Contains(tasks, "Send func(") {
		t.Fatal("z_tasks 不应再生成 Send 字段")
	}
}

// 服务端必须生成 To(clientID) 与按身份解析的出站方法。
func TestGenServerToByClientID(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "server", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}
	svc := readFile(t, filepath.Join(out, "gen", "fixture", "server", "z_service.pb.go"))
	for _, want := range []string{
		"func NewService(resolve func(string) interaction.Conn, eg *interaction.Egress) Service",
		"To(clientID string) Service",
		"PingReq(ctx context.Context, req *fixture.PingReq) (*fixture.PingAns, error)",
		"a.resolver(a.target)",
	} {
		if !strings.Contains(svc, want) {
			t.Fatalf("z_service 缺少 %q", want)
		}
	}
}

// main 必须走 Build → NewService → handler → RegisterHandlers → RegisterTasks → Start。
func TestGenMainAssemblyOrder(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "client", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}
	main := readFile(t, filepath.Join(out, "cmd", "client", "main.go"))
	order := []string{
		"assembly.Build(cfg,",
		"NewService(rt.ClientConn(), rt.Egress())",
		"handlerTelemetry.New(logger, svc)",
		"rt.RegisterHandlers(",
		"rt.RegisterTasks(",
		"rt.Start(ctx)",
	}
	last := -1
	for _, want := range order {
		idx := strings.Index(main, want)
		if idx < 0 {
			t.Fatalf("main.go 缺少 %q", want)
		}
		if idx < last {
			t.Fatalf("%q 顺序错误", want)
		}
		last = idx
	}
	if strings.Contains(main, ".Send = func(") {
		t.Fatal("main.go 不应再出现 task.Send 赋值")
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// 未开启 [cache] 时不得生成 cache 目录，也不得引入 pkg/cache。
func TestGenCacheDisabled(t *testing.T) {
	desc, cfg, _ := fixture(t)
	out := t.TempDir()
	if err := RunGen(desc, cfg, "client", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(out, "cache")); err == nil {
		t.Fatal("未启用 cache 时不应生成 cache 目录")
	}
	main := readFile(t, filepath.Join(out, "cmd", "client", "main.go"))
	if strings.Contains(main, "pkg/cache") || strings.Contains(main, "appcache") {
		t.Fatal("未启用 cache 时 main 不应引入缓存")
	}
	h := readFile(t, filepath.Join(out, "handler", "telemetry", "handlers.go"))
	if strings.Contains(h, "appcache") {
		t.Fatal("未启用 cache 时 handler 不应引用缓存")
	}
}

// 开启 [cache] 时必须生成 cache 层并注入 main 与 handler。
func TestGenCacheEnabled(t *testing.T) {
	desc, cfg, dir := fixture(t)
	// 在 fixture 的 TOML 末尾追加 [cache]
	base := readFile(t, cfg)
	if err := os.WriteFile(cfg, []byte(base+"\n[cache]\nenabled = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_ = dir

	out := t.TempDir()
	if err := RunGen(desc, cfg, "client", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}

	cacheFile := filepath.Join(out, "cache", "cache.go")
	body := readFile(t, cacheFile)
	for _, want := range []string{"type Store struct", "KV *pkgcache.Store", "func New(kv *pkgcache.Store) *Store"} {
		if !strings.Contains(body, want) {
			t.Fatalf("cache/cache.go 缺少 %q", want)
		}
	}

	main := readFile(t, filepath.Join(out, "cmd", "client", "main.go"))
	for _, want := range []string{
		`pkgcache "github.com/lucas-sw/prism/pkg/cache"`,
		`appcache "example.com/fixture/cache"`,
		"pkgcache.New(",
		"cacheStore := appcache.New(kv)",
		"handlerTelemetry.New(logger, svc, cacheStore)",
	} {
		if !strings.Contains(main, want) {
			t.Fatalf("main.go 缺少 %q", want)
		}
	}

	h := readFile(t, filepath.Join(out, "handler", "telemetry", "handlers.go"))
	for _, want := range []string{"Cache *appcache.Store", "cache *appcache.Store"} {
		if !strings.Contains(h, want) {
			t.Fatalf("handler 缺少 %q", want)
		}
	}

	// 重复生成不得覆盖用户修改过的 cache/cache.go
	custom := body + "\n// 业务自定义\n"
	if err := os.WriteFile(cacheFile, []byte(custom), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := RunGen(desc, cfg, "client", out, "example.com/fixture", false, false); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, cacheFile); got != custom {
		t.Fatal("重复生成覆盖了 cache/cache.go")
	}
}
