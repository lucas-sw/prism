package generate_test

import (
	"path/filepath"
	"testing"
)

// 本文件验证「可持有 Service 句柄」：生成 → 编译 → 真实 New/Start/Shutdown。
//
// 与 c2c_test 的区别：这里不关心双端收发，只验证句柄生命周期与公开 API
// 的可用性——宿主（dcps）正是这样内嵌服务的。

// handleTestSource 是写进生成工程的宿主式测试。
const handleTestSource = `package main

import (
	"context"
	"log/slog"
	"os"
	"testing"
	"time"

	pb "example.com/handle/internal/pb/echo"
	client "example.com/handle/internal/boot/echo_client"
	server "example.com/handle/internal/boot/echo_server"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelError}))
}

// TestServerHandle：宿主持有句柄，Run 阻塞、Stop 幂等。
func TestServerHandle(t *testing.T) {
	svc, err := server.New(testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if svc.Runtime == nil || svc.Handler == nil {
		t.Fatalf("句柄字段为空: %+v", svc)
	}
	if svc.API == nil {
		t.Fatal("public 服务应带 API")
	}
	// New 阶段不得监听：Ready 还没关闭。
	select {
	case <-server.Ready():
		t.Fatal("New 阶段不应就绪（说明提前监听了）")
	default:
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runErr := make(chan error, 1)
	go func() { runErr <- svc.Run(ctx) }()

	select {
	case <-server.Ready():
	case <-time.After(5 * time.Second):
		t.Fatal("Run 后 Ready 未关闭")
	}

	// 通过句柄直接调业务方法：不经过网络。
	ans, err := svc.API.Notify(ctx, &pb.NotifyReq{Text: "hi"})
	if err != nil {
		t.Fatalf("API.Notify: %v", err)
	}
	if ans == nil {
		t.Fatal("API.Notify 应返回应答")
	}

	// 重复 Run 必须报错。
	if err := svc.Run(ctx); err == nil {
		t.Fatal("重复 Run 应报错")
	}

	// Stop 幂等，并让 Run 返回 nil。
	sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer scancel()
	if err := svc.Stop(sctx); err != nil {
		t.Fatalf("Stop: %v", err)
	}
	if err := svc.Stop(sctx); err != nil {
		t.Fatalf("Stop 应幂等: %v", err)
	}
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("正常 Stop 后 Run 应返回 nil: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop 后 Run 未返回")
	}
	if server.Runtime != nil {
		t.Fatal("Stop 后包级 Runtime 应置 nil")
	}
}

// TestServerRunFailure：启动失败时 Run 返回错误，且之后 Stop 安全。
func TestServerRunFailure(t *testing.T) {
	svc, err := server.New(testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	// 把 Runtime 置空模拟「未初始化」，Run 必须直接报错而不是 panic。
	svc.Runtime = nil
	if err := svc.Run(context.Background()); err == nil {
		t.Fatal("Runtime 为空时 Run 应报错")
	}
	sctx, scancel := context.WithTimeout(context.Background(), time.Second)
	defer scancel()
	_ = svc.Stop(sctx)
	_ = svc.Stop(sctx)
}

// TestClientHandle：无 public 路由的服务没有 API 字段，句柄仍可用。
func TestClientHandle(t *testing.T) {
	svc, err := client.New(testLogger())
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if svc.Handler == nil {
		t.Fatal("Handler 不应为空")
	}
	// 未 Run 直接 Stop 必须安全。
	sctx, scancel := context.WithTimeout(context.Background(), time.Second)
	defer scancel()
	if err := svc.Stop(sctx); err != nil {
		t.Fatalf("未启动时 Stop 应安全: %v", err)
	}
}
`

// TestServiceHandle 生成工程并运行宿主式测试。
func TestServiceHandle(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/handle", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message LoginReq { string device_mac = 1; }
message LoginAns { bool ok = 1; }
message NotifyReq { string text = 1; }
message NotifyAns { bool ok = 1; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19804"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_mac"

[[route]]
from     = "client"
req      = "NotifyReq"
resp     = "NotifyAns"
req_cmd  = 0x02
resp_cmd = 0x82
public   = true
`,
		"proto/echo/echo.client.toml": `
name      = "echo_client"
dial      = "tcp://127.0.0.1:PORT_19804"
reconnect = "1s"
proto     = "echo.proto"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_mac"

[[route]]
from     = "client"
req      = "NotifyReq"
resp     = "NotifyAns"
req_cmd  = 0x02
resp_cmd = 0x82
`,
	}))

	prepare(t, root, "example.com/handle")
	writeFile(t, filepath.Join(root, "handle_test.go"), handleTestSource)
	run(t, root, "go", "test", "-run", "TestServerHandle|TestServerRunFailure|TestClientHandle", "-count=1", ".")
}
