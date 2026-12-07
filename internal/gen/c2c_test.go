package gen_test

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/lucas-sw/prism/internal/gen"
)

// 本文件是 C2C（Contract → Code，Client → Server）端到端测试：
// 用真实 Pipeline 生成工程、编译、启动进程，验证真实网络收发。

// hasTool 判断外部工具是否可用。
func hasTool(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// skipIfNoTools 在缺少 protoc / go 时跳过。
func skipIfNoTools(t *testing.T) {
	t.Helper()
	if !hasTool("protoc") {
		t.Skip("protoc 不可用，跳过 C2C")
	}
	if !hasTool("protoc-gen-go") {
		t.Skip("protoc-gen-go 不可用，跳过 C2C")
	}
	if !hasTool("go") {
		t.Skip("go 不可用，跳过 C2C")
	}
}

// projectRoot 返回本仓库绝对路径（用于 go.mod replace）。
func projectRoot(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	return root
}

// newProject 建立工程骨架。
func newProject(t *testing.T, module string, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	// 固定依赖版本，避免 go mod tidy 拉取需要更高 Go 版本的 protobuf。
	writeFile(t, filepath.Join(root, "go.mod"), "module "+module+"\n\ngo 1.21\n\nrequire (\n"+
		"\tgithub.com/BurntSushi/toml v1.5.0\n"+
		"\tgithub.com/lucas-sw/prism v0.1.0\n"+
		"\tgoogle.golang.org/protobuf v1.31.0\n)\n")
	writeFile(t, filepath.Join(root, "main.go"), `package main

import (
	"context"
	"os/signal"
	"syscall"

	"`+module+`/gen/boot"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	boot.MustRun(ctx)
}
`)
	for rel, body := range files {
		writeFile(t, filepath.Join(root, rel), body)
	}
	return root
}

// freePort 申请一个空闲端口。
//
// 监听 :0 拿系统分配，再关闭；C2C 用例并行或与本地 demo 冲突时不会互相抢占。
func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("freepor t: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

// withPort 把 files 里的占位符替换成实际端口。
//
// 同一个占位符在 server/client 两份契约里必须解析成同一个端口，
// 因此按占位符缓存，而不是每次替换都申请新端口。
func withPort(t *testing.T, files map[string]string) map[string]string {
	t.Helper()
	ports := map[string]int{}
	out := make(map[string]string, len(files))
	for k, v := range files {
		for _, ph := range []string{"PORT_19801", "PORT_19802", "PORT_19803", "PORT_19804", "PORT_19805", "PORT_19806"} {
			if !strings.Contains(v, ph) {
				continue
			}
			if ports[ph] == 0 {
				ports[ph] = freePort(t)
			}
			v = strings.ReplaceAll(v, ph, strconv.Itoa(ports[ph]))
		}
		out[k] = v
	}
	return out
}

// writeFile 写文件并建目录。
func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// prepare 生成并接入本地 prism。
func prepare(t *testing.T, root, module string) {
	t.Helper()
	if err := gen.Run(root); err != nil {
		t.Fatalf("gen: %v", err)
	}
	run(t, root, "go", "mod", "edit", "-replace", "github.com/lucas-sw/prism="+projectRoot(t))
	run(t, root, "go", "mod", "tidy", "-go=1.21")
	run(t, root, "go", "build", "./...")
}

// run 执行命令。
func run(t *testing.T, dir, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v: %v\n%s", name, args, err, out)
	}
}

// runOnce 编译并运行工程一段时间，返回 stdout+stderr。
func runOnce(t *testing.T, root string, d time.Duration) string {
	t.Helper()
	bin := filepath.Join(root, "app")
	run(t, root, "go", "build", "-o", bin, ".")
	cmd := exec.Command(bin)
	cmd.Dir = root
	// 进程输出由 exec 的 goroutine 写入，必须用带锁的 buffer（strings.Builder 不适配并发读）。
	var buf syncBuffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	time.Sleep(d)
	_ = cmd.Process.Kill()
	_, _ = cmd.Process.Wait()
	return buf.String()
}

// writeHandler 用给定的方法集覆盖服务端 handler/default.go。
//
// 默认骨架是空实现（保证链路通），因此需要验证「载荷往返」或
// 「多方法并存」的用例必须自带一份 handler 实现。
func writeHandler(t *testing.T, root, module, svc, methods string) {
	t.Helper()
	writeFile(t, filepath.Join(root, "services", svc, "handler", "default.go"), `package handler

import (
	pb "`+module+`/gen/pb/echo"
	"`+module+`/services/`+svc+`/reqctx"
)

`+methods)
}

// pingEchoMethod 回显请求载荷。
const pingEchoMethod = `// Ping 回显请求载荷。
func (h *Handler) Ping(ctx *reqctx.ReqCtx, req *pb.PingReq) (*pb.PingAns, error) {
	return &pb.PingAns{Seq: req.GetSeq(), Msg: req.GetMsg()}, nil
}
`

// loginEmptyMethod 是登录路由的空实现（保持 bind 流程可用）。
const loginEmptyMethod = `// Login 处理登录请求。
func (h *Handler) Login(ctx *reqctx.ReqCtx, req *pb.LoginReq) (*pb.LoginAns, error) {
	return &pb.LoginAns{}, nil
}
`

// waitFor 轮询等待日志中出现 want。
func waitFor(t *testing.T, root string, d time.Duration, want string) string {
	t.Helper()
	out := runOnce(t, root, d)
	if !strings.Contains(out, want) {
		t.Fatalf("输出中未找到 %q:\n%s", want, out)
	}
	return out
}

// 场景 1：TCP cmd16 双端对打 + bind + 省略 resp 的单向推送。
func TestC2C_Cmd16_Bind_Unary(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2c16", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message LoginReq { string device_id = 1; }
message LoginAns { bool ok = 1; }

message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }

message KickReq { string reason = 1; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19801"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x01
resp_cmd = 0x81
bind     = "device_id"
name     = "Login"

[[route]]
from    = "client"
req     = "PingReq"
resp    = "PingAns"
req_cmd = 0x10
resp_cmd = 0x90
name    = "Ping"
`,
		"proto/echo/echo.client.toml": `
name = "echo_client"
dial = "tcp://127.0.0.1:PORT_19801"
proto = "echo.proto"

[[route]]
from    = "client"
req     = "PingReq"
resp    = "PingAns"
req_cmd = 0x10
resp_cmd = 0x90
name    = "Ping"
interval = "500ms"
`,
	}))
	prepare(t, root, "example.com/c2c16")
	writeHandler(t, root, "example.com/c2c16", "echo_server", loginEmptyMethod+pingEchoMethod)

	out := runOnce(t, root, 3*time.Second)
	// R5 运行时守卫：interval=500ms，3 秒内至少调度两次。
	// 只断言「有一次应答」会放过「任务注册了但从不调度」。
	if n := strings.Count(out, `"msg":"reply"`); n < 2 {
		t.Fatalf("周期任务应至少调度 2 次（interval=1s，运行 3s），实际 %d 次:\n%s", n, out)
	}
	if !strings.Contains(out, "ping@") {
		t.Fatalf("应答载荷未回显:\n%s", out)
	}
}

// 场景 2：TCP cmd32 双端对打。
func TestC2C_Cmd32(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2c32", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19802"
proto  = "echo.proto"
codec  = "cmd32"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd  = 0x0101
resp_cmd = 0x0181
name = "Ping"
`,
		"proto/echo/echo.client.toml": `
name  = "echo_client"
dial  = "tcp://127.0.0.1:PORT_19802"
proto = "echo.proto"
codec = "cmd32"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd  = 0x0101
resp_cmd = 0x0181
name = "Ping"
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2c32")
	writeHandler(t, root, "example.com/c2c32", "echo_server", pingEchoMethod)
	out := runOnce(t, root, 3*time.Second)
	if !strings.Contains(out, `"msg":"reply"`) || !strings.Contains(out, "ping@") {
		t.Fatalf("cmd32 未跑通:\n%s", out)
	}
}

// 场景 3：TCP envelope（oneof）双端对打。
func TestC2C_Envelope(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2cenv", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }

message Packet {
  uint64 seq = 1;
  oneof body {
    PingReq ping_req = 2;
    PingAns ping_ans = 3;
  }
}
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19803"
proto  = "echo.proto"

[codec]
type = "envelope"
msg  = "Packet"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
name = "Ping"
`,
		"proto/echo/echo.client.toml": `
name  = "echo_client"
dial  = "tcp://127.0.0.1:PORT_19803"
proto = "echo.proto"

[codec]
type = "envelope"
msg  = "Packet"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
name = "Ping"
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2cenv")
	writeHandler(t, root, "example.com/c2cenv", "echo_server", pingEchoMethod)
	out := runOnce(t, root, 3*time.Second)
	if !strings.Contains(out, `"msg":"reply"`) || !strings.Contains(out, "ping@") {
		t.Fatalf("envelope 未跑通:\n%s", out)
	}
}

// 场景 4：同仓多服务经 p.<Service> 调用（含无返回值方法）+ 并发读写 p.Cache。
func TestC2C_FacadeAndConcurrentCache(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2cfa", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19804"
proto  = "echo.proto"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
name = "Ping"
`,
		"proto/echo/echo.client.toml": `
name = "echo_client"
dial = "tcp://127.0.0.1:PORT_19804"
proto = "echo.proto"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
name = "Ping"
interval = "1s"
`,
		// server 暴露带返回值与无返回值两种方法。
		"services/echo_server/api.go": `package echo_server

import (
	"example.com/c2cfa/services/echo_server/service"
	"example.com/c2cfa/services/echo_server/store"
)

// API 是服务对外门面。
type API struct{ svc *service.Service }

// NewAPI 构造对外门面。
func NewAPI(svc *service.Service) *API {
	if svc == nil {
		svc = service.New(store.New())
	}
	return &API{svc: svc}
}

// Version 返回服务版本。
func (a *API) Version() string { return "v1" }

// Notify 无返回值方法：必须能进入 gen/p 的接口。
func (a *API) Notify(id string) {}
`,
		// client 通过 gen/p 调用 server，并并发读写 p.Cache。
		"services/echo_client/api.go": `package echo_client

import (
	"fmt"
	"sync"

	"example.com/c2cfa/gen/p"
	"example.com/c2cfa/services/echo_client/service"
	"example.com/c2cfa/services/echo_client/store"
)

// API 是服务对外门面。
type API struct{ svc *service.Service }

// NewAPI 构造对外门面。
func NewAPI(svc *service.Service) *API {
	if svc == nil {
		svc = service.New(store.New())
	}
	return &API{svc: svc}
}

// Version 返回服务版本。
func (a *API) Version() string { return "v1" }

// Smoke 调用另一个服务并验证本服务 cache 的并发安全（由 main 触发）。
func (a *API) Smoke() string {
	p.EchoServer.Notify("dev-1")
	v := p.EchoServer.Version()

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			key := fmt.Sprintf("k%d", n)
			a.svc.Store.Save(key, "v")
			_, _ = a.svc.Store.Load(key)
		}(i)
	}
	wg.Wait()
	return v
}
`,
	}))
	writeFile(t, filepath.Join(root, "main.go"), `package main

import (
	"context"
	"fmt"
	"os/signal"
	"syscall"
	"time"

	"example.com/c2cfa/gen/boot"
	echoclient "example.com/c2cfa/services/echo_client"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	// 等两个服务起来后，触发跨服务调用与并发缓存读写。
	go func() {
		time.Sleep(1500 * time.Millisecond)
		api := echoclient.NewAPI(nil)
		fmt.Printf("FACADE version=%s\n", api.Smoke())
	}()

	boot.MustRun(ctx)
}
`)
	prepare(t, root, "example.com/c2cfa")
	out := runOnce(t, root, 4*time.Second)
	if !strings.Contains(out, "FACADE version=v1") {
		t.Fatalf("跨服务门面调用失败:\n%s", out)
	}
	if strings.Contains(out, "concurrent map") || strings.Contains(out, "DATA RACE") {
		t.Fatalf("并发缓存存在竞态:\n%s", out)
	}
}

// syncBuffer 是并发安全的输出缓冲。
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

// Write 实现 io.Writer。
func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

// String 返回已写入内容。
func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// TestC2C_BoolOnlyFailureReplies 验证 bool-only 应答的失败态能真实回包。
//
// 协议里应答只有 bool ok = 1：proto3 把 ok=false 编码成 0 字节，
// 失败与「成功且无数据」在线上长度相同。框架必须以「是否收到应答」区分，
// 而不是把已编码的应答当成没有应答丢掉（那会让客户端只能超时）。
func TestC2C_BoolOnlyFailureReplies(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2cbool", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message PingReq { string msg = 1; }

// bool-only 应答：成功与失败都可能编码成 0 字节
message Pong { bool ok = 1; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19805"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "PingReq"
resp     = "Pong"
req_cmd  = 0x01
resp_cmd = 0x81
name     = "Ping"
`,
		"proto/echo/echo.client.toml": `
name = "echo_client"
dial = "tcp://127.0.0.1:PORT_19805"
proto = "echo.proto"

[[route]]
from = "client"
req  = "PingReq"
resp = "Pong"
req_cmd  = 0x01
resp_cmd = 0x81
name = "Ping"
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2cbool")

	// 业务返回「带失败标记的应答 + 错误」：ok=false 编码为 0 字节。
	writeFile(t, filepath.Join(root, "services/echo_server/handler/default.go"), `package handler

import (
	"errors"

	pb "example.com/c2cbool/gen/pb/echo"
	"example.com/c2cbool/services/echo_server/reqctx"
)

// Ping 返回 bool-only 失败应答。
func (h *Handler) Ping(ctx *reqctx.ReqCtx, req *pb.PingReq) (*pb.Pong, error) {
	return &pb.Pong{Ok: false}, errors.New("device offline")
}
`)

	out := runOnce(t, root, 4*time.Second)
	if !strings.Contains(out, `"outcome":"biz_err"`) {
		t.Fatalf("应记为 biz_err:\n%s", out)
	}
	if !strings.Contains(out, `"reply_sent":true`) {
		t.Fatalf("零字节应答也必须回包:\n%s", out)
	}
	if strings.Contains(out, `"task failed"`) {
		t.Fatalf("客户端不应超时:\n%s", out)
	}
}

// TestC2C_DefaultSkeletonReplies 验证「契约写完即可通信」。
//
// 默认骨架是空实现（返回零值应答 + nil error）：客户端必须收到应答，
// 而不是超时。业务语义留待用户填充，但链路先通。
func TestC2C_DefaultSkeletonReplies(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/c2cdef", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message PingReq { uint64 seq = 1; string msg = 2; }
message PingAns { uint64 seq = 1; string msg = 2; }
`,
		"proto/echo/echo.server.toml": `
name   = "echo_server"
listen = "tcp://127.0.0.1:PORT_19806"
proto  = "echo.proto"

[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
name     = "Ping"
`,
		"proto/echo/echo.client.toml": `
name = "echo_client"
dial = "tcp://127.0.0.1:PORT_19806"
proto = "echo.proto"

[[route]]
from = "client"
req  = "PingReq"
resp = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
name = "Ping"
interval = "500ms"
`,
	}))
	// 不覆盖 logic.go：直接用生成的默认空实现。
	prepare(t, root, "example.com/c2cdef")

	out := runOnce(t, root, 3*time.Second)
	if !strings.Contains(out, `"outcome":"ok"`) {
		t.Fatalf("默认实现应正常处理:\n%s", out)
	}
	if !strings.Contains(out, `"reply_sent":true`) {
		t.Fatalf("默认实现必须回包:\n%s", out)
	}
	if n := strings.Count(out, `"msg":"reply"`); n < 2 {
		t.Fatalf("客户端应收到至少 2 次应答，实际 %d:\n%s", n, out)
	}
	if strings.Contains(out, `"task failed"`) {
		t.Fatalf("默认实现不应超时:\n%s", out)
	}
}
