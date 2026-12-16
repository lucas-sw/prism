package ir_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/internal/generate/ir"
)

// project 在临时目录里搭一个最小工程。
func project(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	write(t, filepath.Join(root, "go.mod"), "module example.com/demo\n\ngo 1.21\n")
	for rel, body := range files {
		write(t, filepath.Join(root, rel), body)
	}
	return root
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

const basicProto = `syntax = "proto3";
package echo;
message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }
`

// TestDefaults 验证省略的键被归一化成默认值。
func TestDefaults(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:19700"
[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd = 0x01
resp_cmd = 0x81
`,
	})
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	svc := p.Services[0]
	if svc.Name != "echo_server" {
		t.Fatalf("省略 name 应由文件名推导，得到 %q", svc.Name)
	}
	if svc.Role != ir.RoleServer || svc.Scheme != "tcp" || svc.Addr != "127.0.0.1:19700" {
		t.Fatalf("端点推导错误: %+v", svc)
	}
	if svc.Reconnect != 2*time.Second || svc.Timeout != 5*time.Second {
		t.Fatalf("默认时长错误: reconnect=%v timeout=%v", svc.Reconnect, svc.Timeout)
	}
	if svc.Codec.Type != "cmd16" {
		t.Fatalf("默认 codec 应为 cmd16，得到 %q", svc.Codec.Type)
	}
	if r := svc.Routes[0]; r.Name != "Ping" {
		t.Fatalf("方法名应由 req 推导，得到 %q", r.Name)
	}
}

// TestUnaryWhenRespOmitted 验证省略 resp 判为单向通知。
func TestUnaryWhenRespOmitted(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from = "client"
req  = "PingAns"
req_cmd = 0x02
`,
	})
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	if !p.Services[0].Routes[0].Unary() {
		t.Fatal("省略 resp 应为单向通知")
	}
}

// TestUseSingleLevel 验证 1 层 use：标量本地覆盖、路由追加。
func TestUseSingleLevel(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.spec.toml": `
codec = "cmd32"
timeout = "9s"
[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd = 0x01
resp_cmd = 0x81
`,
		"proto/echo/echo.server.toml": `
use    = "echo.spec.toml"
listen = "tcp://127.0.0.1:1"
timeout = "3s"
[[route]]
from = "server"
req  = "PingAns"
req_cmd = 0x02
`,
	})
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	svc := p.Services[0]
	if svc.Codec.Type != "cmd32" {
		t.Fatalf("codec 应继承 spec，得到 %q", svc.Codec.Type)
	}
	if svc.Timeout != 3*time.Second {
		t.Fatalf("标量应本地覆盖，得到 %v", svc.Timeout)
	}
	if len(svc.Routes) != 2 {
		t.Fatalf("路由应追加合并，得到 %d 条", len(svc.Routes))
	}
}

// TestUseRecursiveRejected 验证 2 层 use 被拒绝。
func TestUseRecursiveRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.spec.toml": `
use = "other.spec.toml"
[[route]]
from = "client"
req  = "PingReq"
req_cmd = 0x01
`,
		"proto/echo/echo.server.toml": `
use    = "echo.spec.toml"
listen = "tcp://127.0.0.1:1"
`,
	})
	if _, err := ir.Build(root); err == nil || !strings.Contains(err.Error(), "1 层继承") {
		t.Fatalf("递归 use 应被拒绝，得到 %v", err)
	}
}

// TestUnknownKeyRejected 验证未知顶层键报错。
func TestUnknownKeyRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
timout = "5s"
`,
	})
	if _, err := ir.Build(root); err == nil || !strings.Contains(err.Error(), "未知顶层键") {
		t.Fatalf("未知键应报错，得到 %v", err)
	}
}

// TestEndpointConflictRejected 验证同端口冲突。
func TestEndpointConflictRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/a/a.proto": basicProto,
		"proto/a/a.server.toml": `
name = "a_server"
listen = "tcp://127.0.0.1:19700"
[[route]]
from = "client"
req  = "PingReq"
req_cmd = 0x01
`,
		"proto/b/b.server.toml": `
name = "b_server"
listen = "tcp://127.0.0.1:19700"
[[route]]
from = "client"
req  = "PingReq"
req_cmd = 0x01
`,
	})
	if _, err := ir.Build(root); err == nil || !strings.Contains(err.Error(), "都监听") {
		t.Fatalf("端口冲突应报错，得到 %v", err)
	}
}

// TestCmdOutOfRange 验证 cmd16 命令号越界。
func TestCmdOutOfRange(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from = "client"
req  = "PingReq"
req_cmd = 0x7FFFFFFF
`,
	})
	// 命令号本身在 ir 层合法（uint32），越界由 codec 驱动校验。
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Services[0].Routes[0].Cmd != 0x7FFFFFFF {
		t.Fatal("ir 层应保留原始命令号")
	}
}

// TestBindOnlyFromClient 验证 bind 只能由 client 发起。
func TestBindOnlyFromClient(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from = "server"
req  = "PingReq"
req_cmd = 0x01
bind = "msg"
`,
	})
	if _, err := ir.Build(root); err == nil || !strings.Contains(err.Error(), "登录绑定") {
		t.Fatalf("server 发起 bind 应报错，得到 %v", err)
	}
}

// TestIntervalParsed 验证 interval 被解析为时长。
func TestIntervalParsed(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.client.toml": `
dial = "tcp://127.0.0.1:1"
[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd = 0x01
resp_cmd = 0x81
[route.trigger]
interval = "3s"
`,
	})
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	if p.Services[0].Routes[0].Trigger.Interval != 3*time.Second {
		t.Fatalf("interval 解析错误: %v", p.Services[0].Routes[0].Trigger.Interval)
	}
}

// TestDuplicateReqCmdRejected 锁定 R3：重复 req_cmd 必须报错，不能静默丢弃。
//
// 历史缺陷：旧 buildRoute 用 seen[ReqCmd] 先到先得并 continue，
// 后声明的同号命令无声消失，gen 仍 exit 0。
func TestDuplicateReqCmdRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from    = "client"
req     = "PingReq"
req_cmd = 0x02
[[route]]
from    = "client"
req     = "PingAns"
req_cmd = 0x02
`,
	})
	_, err := ir.Build(root)
	if err == nil {
		t.Fatal("重复 req_cmd 必须报错，不能静默丢弃")
	}
	if !strings.Contains(err.Error(), "重复") {
		t.Fatalf("错误应指明命令号重复，得到 %v", err)
	}
}

// TestDuplicateRespCmdRejected 锁定同一缺陷的应答侧。
func TestDuplicateRespCmdRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
[[route]]
from     = "client"
req      = "PingAns"
resp     = "PingReq"
req_cmd  = 0x02
resp_cmd = 0x81
`,
	})
	if _, err := ir.Build(root); err == nil || !strings.Contains(err.Error(), "重复") {
		t.Fatalf("重复 resp_cmd 应报错，得到 %v", err)
	}
}

// TestRouteModel 固化四种业务模型的判定。
//
// 模型 = 谁发起 × 要不要回，与 interval 正交（interval 只是调度属性）。
func TestRouteModel(t *testing.T) {
	cli := ir.RoleClient
	srv := ir.RoleServer
	cases := []struct {
		name string
		r    ir.Route
		role ir.Role
		want ir.Model
	}{
		{"send-recv", ir.Route{From: cli, Resp: "Ans"}, cli, ir.ModelSendRecv},
		{"send-only", ir.Route{From: cli}, cli, ir.ModelSendOnly},
		{"recv-send", ir.Route{From: cli, Resp: "Ans"}, srv, ir.ModelRecvSend},
		{"recv-only", ir.Route{From: cli}, srv, ir.ModelRecvOnly},
	}
	for _, c := range cases {
		if got := c.r.Model(c.role); got != c.want {
			t.Fatalf("%s: Model() = %v, want %v", c.name, got, c.want)
		}
	}
}

// TestIntervalOnReceiverRejected 接收端挂 interval 永远不会触发，必须报错。
func TestIntervalOnReceiverRejected(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.server.toml": `
listen = "tcp://127.0.0.1:1"
[[route]]
from     = "client"
req      = "PingReq"
req_cmd  = 0x01
[route.trigger]
interval = "1s"
`,
	})
	_, err := ir.Build(root)
	if err == nil || !strings.Contains(err.Error(), "trigger") {
		t.Fatalf("接收端 trigger 应报错，得到 %v", err)
	}
}

// TestIntervalOnSenderAllowed 发起端两种模型都可挂 interval（send-recv / send-only）。
func TestIntervalOnSenderAllowed(t *testing.T) {
	root := project(t, map[string]string{
		"proto/echo/echo.proto": basicProto,
		"proto/echo/echo.client.toml": `
dial = "tcp://127.0.0.1:1"
[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
[route.trigger]
interval = "1s"
[[route]]
from     = "client"
req      = "PingAns"
req_cmd  = 0x02
[route.trigger]
interval = "2s"
`,
	})
	p, err := ir.Build(root)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(p.Services[0].TriggerRoutes()); n != 2 {
		t.Fatalf("两条周期路由都应保留，得到 %d", n)
	}
}

// TestGroupKeywordRemoved 锁定 group 关键字已删除：写了要报未知键。
func TestGroupKeywordRemoved(t *testing.T) {
	root := project(t, map[string]string{
		"proto/x/x.proto": `syntax = "proto3";
package x;
message PingReq {}
message PingAns {}
`,
		"proto/x/x.client.toml": `
name = "cli"
dial = "tcp://127.0.0.1:9000"
proto = "x.proto"

[[route]]
from = "client"
req = "PingReq"
resp = "PingAns"
req_cmd = 0x01
resp_cmd = 0x81
group = "order"
`,
	})
	if _, err := ir.Build(root); err == nil {
		t.Fatal("group 关键字应已删除，写了应报未知路由键")
	}
}

// TestOSSAddresses 验证旧字符串、单元素数组及多地址都走同一个切片契约。
func TestOSSAddresses(t *testing.T) {
	for _, tc := range []struct {
		value string
		count int
	}{
		{`"https://one.example"`, 1},
		{`["https://one.example"]`, 1},
		{`["a=https://one.example","c=https://two.example"]`, 2},
		{`["https://one.example","https://two.example"]`, 2},
		{`["a=https://one.example","a=https://two.example"]`, 0},
		{`["file:///tmp"]`, 0},
		{`["https://one.example",3]`, 0},
		{`[]`, 0},
	} {
		root := project(t, map[string]string{
			"proto/echo/echo.proto": basicProto,
			"proto/echo/echo.server.toml": `listen = "tcp://127.0.0.1:19700"
[httpproxy]
enabled = true
oss_origins = ` + tc.value + `
[[route]]
from="client"
req="PingReq"
resp="PingAns"
req_cmd=1
resp_cmd=129
`,
		})
		p, err := ir.Build(root)
		if tc.count == 0 {
			if err == nil {
				t.Errorf("accepted %s", tc.value)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.value, err)
			continue
		}
		if list := p.Services[0].HTTPProxy.OSSOrigins; len(list) != tc.count {
			t.Errorf("%s got %v", tc.value, list)
		}
	}
}

// TestHTTPProxyKeys 验证新旧配置得到相同的监听地址、下载入口与源站。
func TestHTTPProxyKeys(t *testing.T) {
	for _, tc := range []struct {
		name     string
		config   string
		conflict string
	}{
		{"current", `listen_addr = "0.0.0.0:7001"
download_base_url = "http://172.168.18.1:7001"
oss_origins = ["https://a.example"]`, ""},
		{"legacy", `addr = "0.0.0.0:7001"
self_addr = "http://172.168.18.1:7001"
oss = "https://a.example"`, ""},
		{"mixed", `listen_addr = "0.0.0.0:7001"
self_addr = "http://172.168.18.1:7001"
oss = ["https://a.example"]`, ""},
		{"listen conflict", `addr = ":7001"
listen_addr = ""`, "listen_addr"},
		{"download conflict", `self_addr = ""
download_base_url = "http://172.168.18.1:7001"`, "download_base_url"},
		{"origin conflict", `oss = "https://a.example"
oss_origins = ["https://b.example"]`, "oss_origins"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := project(t, map[string]string{
				"proto/echo/echo.proto": basicProto,
				"proto/echo/echo.server.toml": `listen = "tcp://127.0.0.1:19700"
[httpproxy]
enabled = true
ca_dir = "/appops/dcps/ssl"
` + tc.config + `
[[route]]
from = "client"
req = "PingReq"
resp = "PingAns"
req_cmd = 1
resp_cmd = 129
`,
			})
			p, err := ir.Build(root)
			if tc.conflict != "" {
				if err == nil || !strings.Contains(err.Error(), tc.conflict) || !strings.Contains(err.Error(), "不能同时配置") {
					t.Fatalf("expected %s conflict, got %v", tc.conflict, err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			fp := p.Services[0].HTTPProxy
			if fp.CADir != "/appops/dcps/ssl" || fp.ListenAddr != "0.0.0.0:7001" || fp.DownloadBaseURL != "http://172.168.18.1:7001" || len(fp.OSSOrigins) != 1 || fp.OSSOrigins[0] != "https://a.example" {
				t.Fatalf("unexpected proxy config: %+v", fp)
			}
		})
	}
}
