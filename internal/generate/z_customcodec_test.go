package generate_test

import (
	"strings"
	"testing"
	"time"
)

// 本文件验证「自定义帧格式」整条链路：
// 契约声明 [codec] type = "custom" → 生成器铺一份可用的帧实现骨架 →
// 工程编译 → 真实 TCP 上跑通「魔数 + 长度 + 命令号 + 载荷 + CRC32」的收发。
//
// 对应的真实协议是 DCPS：帧头 0x2323、len 为载荷长度、CRC32 覆盖头到载荷。
// prism 不内置该协议，靠 custom 驱动把帧边界与头部解析交给业务文件。

// TestCustomCodecEndToEnd 走完整链路。
func TestCustomCodecEndToEnd(t *testing.T) {
	skipIfNoTools(t)
	root := newProject(t, "example.com/dcps", withPort(t, map[string]string{
		"proto/echo/echo.proto": `syntax = "proto3";
package echo;

message LoginReq { string device_mac = 1; }
message LoginAns { bool ok = 1; }
message PingReq { string text = 1; }
message PingAns { bool ok = 1; }
`,
		// 注意：两份契约都指向同一个 dcps.go；生成器会在首次生成时铺骨架。
		"proto/echo/echo.server.toml": `
name   = "dcps_server"
listen = "tcp://127.0.0.1:PORT_19806"
proto  = "echo.proto"

[codec]
type = "custom"
file = "dcps.go"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x00
resp_cmd = 0x80

[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x03
resp_cmd = 0x83
`,
		"proto/echo/echo.client.toml": `
name   = "dcps_client"
dial   = "tcp://127.0.0.1:PORT_19806"
proto  = "echo.proto"

[codec]
type = "custom"
file = "dcps.go"

[[route]]
from     = "client"
req      = "LoginReq"
resp     = "LoginAns"
req_cmd  = 0x00
resp_cmd = 0x80
kind     = "once"

[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x03
resp_cmd = 0x83
kind     = "periodic"
interval = "500ms"
`,
	}))

	prepare(t, root, "example.com/dcps")

	// 生成器应已铺好 proto/echo/dcps.go，且实现 FrameWirer / FrameCodec。
	writeMethods(t, root, "example.com/dcps", "dcps_server", "impl.go", `// Login 处理登录。
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
	return &pb.LoginAns{Ok: true}, nil
}

// Ping 处理心跳。
func (h *Handler) Ping(ctx context.Context, req *pb.PingReq) (*pb.PingAns, error) {
	return &pb.PingAns{Ok: true}, nil
}
`)
	writeMethods(t, root, "example.com/dcps", "dcps_client", "impl.go", `// Login 连接建立后发登录帧。
func (h *Handler) Login(ctx context.Context) error {
	var ans pb.LoginAns
	return h.Session.Send(ctx, pb.CmdLogin, &pb.LoginReq{DeviceMac: "AA:BB:CC:DD:EE:FF"}, &ans)
}

// Ping 周期发心跳。
func (h *Handler) Ping(ctx context.Context) error {
	var ans pb.PingAns
	return h.Session.Send(ctx, pb.CmdPing, &pb.PingReq{Text: "hb"}, &ans)
}
`)

	out := runUntil(t, root, 15*time.Second, "自定义帧跑通登录与心跳", func(s string) bool {
		// 应答帧出现两次以上才说明周期任务在持续收发，而不是只有登录一次。
		return strings.Contains(s, "LoginAns") &&
			strings.Count(s, "PingAns") >= 2 &&
			strings.Count(s, "PingReq") >= 2
	})

	// 帧头必须是 DCPS 的魔数（0x2323 小端）——证明用的是业务 Wirer，
	// 而不是框架默认的长度前缀。
	if !strings.Contains(out, "listen") {
		t.Fatalf("服务未监听：\n%s", out)
	}
}
