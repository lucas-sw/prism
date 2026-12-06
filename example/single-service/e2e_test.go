package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	echopb "example.com/single-service/apps/echo/proto"
	"example.com/single-service/internal/app"
	"github.com/lucas-sw/prism/pkg/assembly"
)

// TestSingleServiceEcho 单服务端到端：真实 TCP 登录 + 回显。
func TestSingleServiceEcho(t *testing.T) {
	// 动态端口，写入临时 prism.toml
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	addr := fmt.Sprintf("127.0.0.1:%d", port)

	cfg := fmt.Sprintf("[log]\nlevel = \"error\"\n\n[services.echo]\nlisten = %q\ntimeout = 5\n", addr)
	cfgPath := filepath.Join(t.TempDir(), "prism.toml")
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run(ctx, app.WithConfigPath(cfgPath)) }()

	// 等监听就绪
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", addr, 50*time.Millisecond); err == nil {
			_ = c.Close()
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// 真实 TCP 客户端：登录 + 回显
	cliCfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: "probe", Role: "client", Addr: addr, ClientID: "probe-1"},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}
	cli, err := assembly.Build(cliCfg, assembly.Blueprint{
		Protocol:  echopb.Protocol{},
		SetupPeer: echopb.RegisterSeq,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := cli.Start(ctx); err != nil {
		t.Fatalf("客户端启动失败: %v", err)
	}
	defer func() { _ = cli.Shutdown(context.Background()) }()

	if err := cli.Egress().Call(ctx, cli.ClientConn(), echopb.CmdLoginReq,
		&echopb.LoginReq{ClientId: "probe-1"}, &echopb.LoginAns{}); err != nil {
		t.Fatalf("登录失败: %v", err)
	}
	ans := &echopb.EchoAns{}
	if err := cli.Egress().Call(ctx, cli.ClientConn(), echopb.CmdEchoReq,
		&echopb.EchoReq{ClientId: "probe-1", Payload: "hello prism"}, ans); err != nil {
		t.Fatalf("回显失败: %v", err)
	}
	if ans.GetPayload() != "hello prism" || ans.GetLength() != 11 {
		t.Fatalf("回显不符: %+v", ans)
	}

	// 优雅退出
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app.Run 应正常退出: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("app.Run 退出超时")
	}
}
