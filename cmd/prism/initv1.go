package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// V1 的 prism init：生成一个「开箱可运行」的双端工程。
//
//	proto/echo/echo.proto          PingReq / PingAns
//	proto/echo/echo.server.toml    listen -> services/echo_server/
//	proto/echo/echo.client.toml    dial   -> services/echo_client/
//	go.mod / main.go               main 同进程拉起 Server 与 Client
//
// 目录契约：proto/（手写）、gen/（全自动生成）、services/（手写）。

// cmdInitV1 实现 prism init <dir> [-m <module>]。
func cmdInitV1(args []string) int {
	dir, module := ".", ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-h" || a == "--help":
			printInitV1Usage()
			return 0
		case a == "-m" || a == "--module" || a == "-module":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "✗ -m 缺少取值")
				return 2
			}
			i++
			module = args[i]
		case strings.HasPrefix(a, "-m=") || strings.HasPrefix(a, "--module="):
			module = a[strings.Index(a, "=")+1:]
		case strings.HasPrefix(a, "-"):
			fmt.Fprintf(os.Stderr, "✗ 未知参数 %q\n", a)
			return 2
		default:
			dir = a
		}
	}
	if strings.Contains(dir, "/") && !strings.HasPrefix(dir, ".") {
		if strings.Contains(dir, ".") && !strings.HasPrefix(dir, "./") {
			fmt.Fprintf(os.Stderr, "✗ init 失败: [init:arg] %q 看起来像 Go module 路径\n  -> Hint: 请使用：prism init <目录名> -m <module>\n", dir)
			return 1
		}
	}
	if err := initProjectV1(dir, module); err != nil {
		fmt.Fprintln(os.Stderr, "✗ init 失败:", err)
		return 1
	}
	return 0
}

// printInitV1Usage 打印 init 用法。
func printInitV1Usage() {
	fmt.Print(`用法:
  prism init [dir] [-m|--module <go-module>]

  dir  工程落盘目录（默认 .）；不存在时逐级创建
  -m   写进 go.mod 的 module；省略时取目录名
`)
}

// initProjectV1 落盘一个可运行的双端示例工程。
func initProjectV1(dir, module string) error {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if module == "" {
		module = filepath.Base(abs)
	}

	files := map[string]string{
		"go.mod":                      goModV1(module),
		"main.go":                     mainV1(module),
		"proto/echo/echo.proto":       echoProtoV1(),
		"proto/echo/echo.server.toml": echoServerV1(),
		"proto/echo/echo.client.toml": echoClientV1(),
		// 预置客户端发送实现：生成器的空骨架不自动发包，
		// 这份文件让 demo 开箱即有流量（同名方法，gen 不会覆盖）。
		"services/echo_client/handler/ping.go": echoClientPingV1(module),
	}
	// 已存在的文件一律跳过（不覆盖任何用户内容）。
	var created []string
	for _, rel := range sortedKeysV1(files) {
		path := filepath.Join(abs, rel)
		if _, err := os.Stat(path); err == nil {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(files[rel]), 0o644); err != nil {
			return err
		}
		created = append(created, rel)
	}
	for _, d := range []string{"gen", "services"} {
		if err := os.MkdirAll(filepath.Join(abs, d), 0o755); err != nil {
			return err
		}
	}

	fmt.Printf("✓ 初始化完成\n  目录    %s\n  模块    %s\n\n", abs, module)
	fmt.Printf("  新创建（%d）：\n", len(created))
	for _, f := range created {
		fmt.Printf("    %s\n", f)
	}
	cd := ""
	if rel, err := filepath.Rel(mustGetwd(), abs); err == nil && rel != "." {
		cd = "cd " + rel + " && "
	}
	fmt.Printf("\n  下一步：\n    %sprism gen\n    go mod tidy\n    go run .\n", cd)
	return nil
}

// mustGetwd 返回当前目录；失败时返回空串。
func mustGetwd() string {
	wd, err := os.Getwd()
	if err != nil {
		return ""
	}
	return wd
}

// sortedKeysV1 返回有序的文件键。
func sortedKeysV1(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

// goModV1 生成 go.mod。
//
// 两条分支的版本写法不同，别把两者混用：
//   - 本地构建（moduleDir 非空）：require 写占位版本 v0.0.0，真正来源是下面的
//     replace。这个 v0.0.0 永远不会被下载，只在本机成立。
//   - 发布版：require 必须写真实存在的 tag（depVersion），否则别的机器
//     go mod tidy 会报 "unknown revision"，整个工程无法编译。
func goModV1(module string) string {
	const req = "github.com/lucas-sw/prism"
	if moduleDir != "" {
		// 本地构建的 CLI：直接把依赖指到源码，省掉手写 replace。
		return "module " + module + "\n\ngo 1.21\n\nrequire (\n" +
			"\tgithub.com/BurntSushi/toml v1.5.0\n" +
			"\t" + req + " v0.0.0\n" +
			"\tgoogle.golang.org/protobuf v1.31.0\n)\n\n" +
			"// 下面这行指向构建机的源码目录，只在本机有效。\n" +
			"// 换机器 / 进 CI 时删掉它，并把上面的 v0.0.0 改成真实版本（如 " + depVersion + "）。\n" +
			"replace " + req + " => " + moduleDir + "\n"
	}
	return "module " + module + "\n\ngo 1.21\n\nrequire (\n" +
		"\tgithub.com/BurntSushi/toml v1.5.0\n" +
		"\t" + req + " " + depVersion + "\n" +
		"\tgoogle.golang.org/protobuf v1.31.0\n)\n"

}

// mainV1 生成同进程双端入口：先起 server，再起 client。
func mainV1(module string) string {
	return `package main

import (
	"context"
	"os/signal"
	"syscall"

	"` + module + `/gen/boot"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	boot.MustRun(ctx)
}
`
}

// echoClientPingV1 生成客户端的周期发送实现（demo 开箱即可通信）。
func echoClientPingV1(module string) string {
	return `package handler

import (
	"time"

	pb "` + module + `/gen/pb/echo"
	"` + module + `/services/echo_client/reqctx"
)

// Ping 每 2 秒发一次（周期见 Timer，默认值来自契约的 interval）。
//
// 业务自己构造报文、自己发送：应答就在 Send 的返回值里，不需要额外回调。
func (h *Handler) Ping(ctx *reqctx.ReqCtx) error {
	var ans pb.PingAns
	return ctx.Session.Send(pb.CmdPing, &pb.PingReq{Msg: "ping@" + time.Now().Format("15:04:05")}, &ans)
}
`
}

// echoProtoV1 生成示例协议。
func echoProtoV1() string {
	return `syntax = "proto3";

package echo;

// 不必写 option go_package：prism gen 会自动注入 gen/pb。

message PingReq {
  uint64 seq = 1;
  string msg = 2;
}

message PingAns {
  uint64 seq = 1;
  string msg = 2;
}
`
}

// echoServerV1 生成 server 端点契约。
func echoServerV1() string {
	return `# echo 服务端：listen 决定它是 server（一个 TOML = 一个服务）
name      = "echo_server"
listen    = "tcp://127.0.0.1:19700"
timeout   = "5s"
codec     = "cmd16"
proto     = "echo.proto"

# 方法名与报文名 1:1：PingReq → Ping
[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
`
}

// echoClientV1 生成 client 端点契约。
func echoClientV1() string {
	return `# echo 客户端：dial 决定它是 client
name      = "echo_client"
dial      = "tcp://127.0.0.1:19700"
reconnect = "2s"
timeout   = "5s"
codec     = "cmd16"
proto     = "echo.proto"

# 每 2s 发一次 Ping（kind = periodic 生成 Ping(ctx) error + Timer）
[[route]]
from     = "client"
req      = "PingReq"
resp     = "PingAns"
req_cmd  = 0x01
resp_cmd = 0x81
kind     = "periodic"
interval = "2s"
`
}
