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

// runUntil 编译并运行工程，直到 pred 成立或超时，然后杀掉进程返回全部输出。
//
// 早期实现在这里 sleep 固定时长再断言。CI 上会偶发失败：客户端首次拨号可能
// 撞上服务端还没 listen，按 reconnect 退避重拨，等真正连上时窗口已经用完，
// 断言只能看到重拨日志。改成轮询输出后，成功路径比固定 sleep 更快，失败路径
// 也能拿到完整日志（固定 sleep 超时只能看到空输出）。
func runUntil(t *testing.T, root string, timeout time.Duration, desc string, pred func(string) bool) string {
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
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()

	deadline := time.Now().Add(timeout)
	for {
		out := buf.String()
		if pred(out) {
			return out
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("%s：%s 内未达成，输出：\n%s", desc, timeout, out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// outFrame 是本端发出的帧在日志里的标记。
const outFrame = "\"dir\":\"out\""

// hasOut 判断日志里既出现过本端发出的帧，又包含全部 want。
func hasOut(s string, want ...string) bool {
	if !strings.Contains(s, outFrame) {
		return false
	}
	for _, w := range want {
		if !strings.Contains(s, w) {
			return false
		}
	}
	return true
}

// writeHandler 用给定的方法集覆盖服务端 handler/default.go。
//
// 默认骨架是空实现（保证链路通），因此需要验证「载荷往返」或
// 「多方法并存」的用例必须自带一份 handler 实现。
// writeMethods 用一个文件承载测试要覆盖的业务方法。
//
// 生成器是「一个报文一个文件」，这里统一写进 _test_impl.go：
// 先把生成出来的骨架文件删掉，避免同名方法重复声明。
func writeMethods(t *testing.T, root, module, svc, file string, methods string, extraImports ...string) {
	t.Helper()
	dir := filepath.Join(root, "services", svc, "handler")
	for _, name := range []string{"login.go", "ping.go", "kick.go", "notify.go"} {
		_ = os.Remove(filepath.Join(dir, name))
	}
	var imps string
	if strings.Contains(methods, "context.") {
		imps += "\t\"context\"\n"
	}
	if strings.Contains(methods, "fmt.") {
		imps += "\t\"fmt\"\n"
	}
	for _, im := range extraImports {
		imps += "\t\"" + im + "\"\n"
	}
	writeFile(t, filepath.Join(dir, file), `package handler

import (
	pb "`+module+`/gen/pb/echo"
`+imps+`)

`+methods)
}

// pingSendMethod 是客户端的周期发送实现：业务自己构造报文并 Send。
const pingSendMethod = `// Ping 周期发送请求（客户端）。
func (h *Handler) Ping(ctx context.Context) error {
	var ans pb.PingAns
	return h.Session.Send(ctx, pb.CmdPing, &pb.PingReq{Msg: "echo: ping@" + time.Now().Format("15:04:05")}, &ans)
}
`

// pingSendPongMethod 是应答为 Pong 的变体。
const pingSendPongMethod = `// Ping 周期发送请求（客户端）。
func (h *Handler) Ping(ctx context.Context) error {
	var ans pb.Pong
	return h.Session.Send(ctx, pb.CmdPing, &pb.PingReq{Msg: "echo: ping@" + time.Now().Format("15:04:05")}, &ans)
}
`

// pingEchoMethod 回显请求载荷。
const pingEchoMethod = `// Ping 回显请求载荷（并打一行日志，供验收断言）。
func (h *Handler) Ping(ctx context.Context, req *pb.PingReq) (*pb.PingAns, error) {
	fmt.Println("echo:", req.GetMsg())
	return &pb.PingAns{Seq: req.GetSeq(), Msg: req.GetMsg()}, nil
}
`

// loginEmptyMethod 是登录路由的空实现（保持 bind 流程可用）。
const loginEmptyMethod = `// Login 处理登录请求。
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
	return &pb.LoginAns{}, nil
}
`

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

[[route]]
from    = "client"
req     = "PingReq"
resp    = "PingAns"
req_cmd = 0x10
resp_cmd = 0x90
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

[route.trigger]
interval = "500ms"
`,
	}))
	prepare(t, root, "example.com/c2c16")
	writeMethods(t, root, "example.com/c2c16", "echo_server", "impl_biz.go", loginEmptyMethod+pingEchoMethod)
	writeMethods(t, root, "example.com/c2c16", "echo_client", "impl_send.go", pingSendMethod, "time")

	// R5 运行时守卫：interval=500ms，必须真的调度多次。
	// 只断言「有一次应答」会放过「任务注册了但从不调度」。
	runUntil(t, root, 20*time.Second, "周期任务至少调度 2 次且回显载荷", func(out string) bool {
		return strings.Count(out, outFrame) >= 2 && strings.Contains(out, "echo: ping@")
	})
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

[route.trigger]
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2c32")
	writeMethods(t, root, "example.com/c2c32", "echo_server", "impl_biz.go", pingEchoMethod)
	writeMethods(t, root, "example.com/c2c32", "echo_client", "impl_send.go", pingSendMethod, "time")
	runUntil(t, root, 20*time.Second, "cmd32 双端收发跑通", func(out string) bool {
		return hasOut(out, "echo: ping@")
	})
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

[route.trigger]
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2cenv")
	writeMethods(t, root, "example.com/c2cenv", "echo_server", "impl_biz.go", pingEchoMethod)
	writeMethods(t, root, "example.com/c2cenv", "echo_client", "impl_send.go", pingSendMethod, "time")
	runUntil(t, root, 20*time.Second, "envelope 双端收发跑通", func(out string) bool {
		return hasOut(out, "echo: ping@")
	})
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

[route.trigger]
interval = "1s"
`,
		// server 暴露带返回值与无返回值两种方法。
		"services/echo_server/api.go": `package echo_server

import (
	"example.com/c2cfa/services/echo_server/store"
)

// API 是服务对外门面。
type API struct{ Store *store.Store }

// NewAPI 构造对外门面。
func NewAPI(st *store.Store) *API {
	if st == nil {
		st = store.New()
	}
	return &API{Store: st}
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
	"example.com/c2cfa/services/echo_client/store"
)

// API 是服务对外门面。
type API struct{ Store *store.Store }

// NewAPI 构造对外门面。
func NewAPI(st *store.Store) *API {
	if st == nil {
		st = store.New()
	}
	return &API{Store: st}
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
			a.Store.Save(key, "v")
			_, _ = a.Store.Load(key)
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
	// 门面调用出现后仍要多跑一会儿，确保并发写缓存的 goroutine 真的执行过。
	start := time.Now()
	out := runUntil(t, root, 20*time.Second, "跨服务门面调用返回 v1", func(out string) bool {
		return strings.Contains(out, "FACADE version=v1") && time.Since(start) > 3*time.Second
	})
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

[route.trigger]
interval = "1s"
`,
	}))
	prepare(t, root, "example.com/c2cbool")

	writeMethods(t, root, "example.com/c2cbool", "echo_client", "impl_send.go", pingSendPongMethod, "time")

	// 业务返回「带失败标记的应答 + 错误」：ok=false 编码为 0 字节。
	_ = os.Remove(filepath.Join(root, "services/echo_server/handler/ping.go"))
	writeFile(t, filepath.Join(root, "services/echo_server/handler/ping_impl.go"), `package handler

import (
	"context"
	"errors"

	pb "example.com/c2cbool/gen/pb/echo"
)

// Ping 返回 bool-only 失败应答。
func (h *Handler) Ping(ctx context.Context, req *pb.PingReq) (*pb.Pong, error) {
	return &pb.Pong{Ok: false}, errors.New("device offline")
}
`)

	out := runUntil(t, root, 20*time.Second, "bool-only 失败应答回包", func(out string) bool {
		return strings.Contains(out, `"outcome":"biz_err"`) && strings.Contains(out, `"reply_sent":true`)
	})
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

[route.trigger]
interval = "500ms"
`,
	}))
	prepare(t, root, "example.com/c2cdef")

	// 服务端保持生成的默认实现；客户端补一份真实发送（骨架不再自动发包）。
	writeMethods(t, root, "example.com/c2cdef", "echo_client", "impl_send.go", pingSendMethod, "time")

	out := runUntil(t, root, 20*time.Second, "默认实现回包至少 2 次", func(out string) bool {
		return strings.Contains(out, `"outcome":"ok"`) &&
			strings.Contains(out, `"reply_sent":true`) &&
			strings.Count(out, outFrame) >= 2
	})
	if strings.Contains(out, `"task failed"`) {
		t.Fatalf("默认实现不应超时:\n%s", out)
	}
}
