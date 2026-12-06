package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/app"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// cloud 是真实 TCP 起的主云/备云模拟端点（框架装配，非 mock）。
type cloud struct {
	rt       *assembly.Runtime
	forwards atomic.Int64
}

// startCloud 在 addr 上起真实 TCP 服务端。
func (c *cloud) start(t *testing.T, name, addr string) {
	t.Helper()
	cfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: name, Role: "server", Addr: addr},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  ogcppb.Protocol{},
		SetupPeer: ogcppb.RegisterSeq,
		LoginCmd:  ogcppb.CmdLoginReq,
		LoginKey: func(m proto.Message) string {
			if r, ok := m.(*ogcppb.LoginReq); ok {
				return r.GetClientId()
			}
			return ""
		},
		Handlers: map[uint32]interaction.Handler{
			ogcppb.CmdLoginReq: func(ctx *interaction.Context) error {
				ctx.Resp = &ogcppb.LoginAns{Ok: true}
				return nil
			},
			ogcppb.CmdForwardReq: func(ctx *interaction.Context) error {
				c.forwards.Add(1)
				ctx.Resp = &ogcppb.ForwardAns{Ok: true}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("build cloud %s: %v", name, err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start cloud %s: %v", name, err)
	}
	c.rt = rt
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
}

// peer 等待指定客户端上线。
func (c *cloud) peer(want string, timeout time.Duration) *session.Peer {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, peer := range c.rt.Peers() {
			if peer.ClientID() == want {
				return peer
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// control 由云侧下发控制指令。
func (c *cloud) control(ctx context.Context, clientID, deviceID, cmd string) error {
	peer := c.peer(clientID, 2*time.Second)
	if peer == nil {
		return fmt.Errorf("peer %s not connected", clientID)
	}
	return c.rt.Egress().Call(ctx, peer, ogcppb.CmdControlReq,
		&ogcppb.ControlReq{RequestId: 1, DeviceId: deviceID, Cmd: cmd},
		&ogcppb.ControlAns{})
}

// freePorts 一次性申请互不相同的空闲端口。
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	var ls []net.Listener
	ports := make([]int, 0, n)
	for i := 0; i < n; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("freePorts: %v", err)
		}
		ls = append(ls, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range ls {
		_ = l.Close()
	}
	return ports
}

// writeConfig 用动态端口写临时 prism.toml。
func writeConfig(t *testing.T, ceis, mainC, backup, monitor int) string {
	t.Helper()
	content := fmt.Sprintf(`[log]
level = "error"

[services.ceis]
listen = "127.0.0.1:%d"
timeout = 5
cache = "10m"
cache_max = 10000

[services.ogcp]
dial = "127.0.0.1:%d"
client_id = "ogcp-001"
reconnect = "100ms"
timeout = 5

[services.ogcp_backup]
proto = "ogcp"
dial = "127.0.0.1:%d"
client_id = "ogcp-backup-001"
reconnect = "100ms"
timeout = 5

[services.monitor]
listen = "127.0.0.1:%d"
timeout = 5
cache = "10m"

[services.device]
dial = "127.0.0.1:%d"
client_id = "dev-001"
reconnect = "100ms"
timeout = 5
`, ceis, mainC, backup, monitor, ceis)
	path := filepath.Join(t.TempDir(), "prism.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitFor 短周期轮询直到条件满足。
func waitFor(t *testing.T, name string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", name)
}

// runApp 在后台运行 app.Run，返回取消函数与结果通道。
func runApp(cfgPath string) (context.CancelFunc, chan error) {
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run(ctx, app.WithConfigPath(cfgPath)) }()
	return cancel, errCh
}

// stopApp 取消并等待 app.Run 干净退出。
func stopApp(t *testing.T, cancel context.CancelFunc, errCh chan error) {
	t.Helper()
	cancel()
	select {
	case err := <-errCh:
		if err != nil {
			t.Fatalf("app.Run 应正常退出: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("app.Run 退出超时")
	}
	// 服务 OnStart 里的后台循环在 ctx 取消后才会退出；
	// 等它们收尾，避免与下一个用例的 p.Init 产生全局变量竞争。
	time.Sleep(50 * time.Millisecond)
}

// TestMultiServiceHappyPath 主链路：上报 → 缓存 → 转发 → 监控 → 云端控制下发。
func TestMultiServiceHappyPath(t *testing.T) {
	ports := freePorts(t, 4)
	mainCloud := &cloud{}
	backupCloud := &cloud{}
	mainCloud.start(t, "main-cloud", fmt.Sprintf("127.0.0.1:%d", ports[1]))
	backupCloud.start(t, "backup-cloud", fmt.Sprintf("127.0.0.1:%d", ports[2]))

	cancel, errCh := runApp(writeConfig(t, ports[0], ports[1], ports[2], ports[3]))
	defer cancel()

	// 两个云各自见到自己的客户端（身份不串包）
	waitFor(t, "主备云登录", 3*time.Second, func() bool {
		return mainCloud.peer("ogcp-001", 10*time.Millisecond) != nil &&
			backupCloud.peer("ogcp-backup-001", 10*time.Millisecond) != nil
	})
	if mainCloud.peer("ogcp-backup-001", 10*time.Millisecond) != nil {
		t.Fatal("主备云客户端串包")
	}
	if backupCloud.peer("ogcp-001", 10*time.Millisecond) != nil {
		t.Fatal("备云见到了主云客户端")
	}

	// 上报落缓存 + 转发主云 + 监控计数
	waitFor(t, "上报落缓存", 2*time.Second, func() bool {
		_, ok := p.SvcCeis.API.LastStatus("dev-001")
		return ok
	})
	waitFor(t, "主云收到转发", 2*time.Second, func() bool { return mainCloud.forwards.Load() > 0 })
	waitFor(t, "监控计数", 2*time.Second, func() bool { return p.SvcMonitor.API.EventCount("ceis") > 0 })

	// 云端控制下发：cloud → ogcp → ceis → device
	waitFor(t, "控制下发", 3*time.Second, func() bool {
		return mainCloud.control(context.Background(), "ogcp-001", "dev-001", "reboot") == nil
	})
	waitFor(t, "设备收到指令", 2*time.Second, func() bool {
		if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
			return false
		}
		raw, ok := p.SvcCeis.Cache.Get("cmd:dev-001")
		return ok && string(raw) == "reboot"
	})

	stopApp(t, cancel, errCh)
}

// TestColdStartBackupSelfHeals 备云冷启动断网：首次拨号失败不致命，随后自动恢复。
func TestColdStartBackupSelfHeals(t *testing.T) {
	ports := freePorts(t, 4)
	mainCloud := &cloud{}
	mainCloud.start(t, "main-cloud", fmt.Sprintf("127.0.0.1:%d", ports[1]))

	// 备云暂不启动
	cancel, errCh := runApp(writeConfig(t, ports[0], ports[1], ports[2], ports[3]))
	defer cancel()

	// 其他服务照常工作
	waitFor(t, "主云登录", 3*time.Second, func() bool {
		return mainCloud.peer("ogcp-001", 10*time.Millisecond) != nil
	})
	waitFor(t, "上报仍工作", 3*time.Second, func() bool {
		_, ok := p.SvcCeis.API.LastStatus("dev-001")
		return ok
	})

	// 延迟拉起备云，ogcp_backup 应在重连周期内自动连上
	backupCloud := &cloud{}
	backupCloud.start(t, "backup-cloud", fmt.Sprintf("127.0.0.1:%d", ports[2]))
	waitFor(t, "备云自动重连", 3*time.Second, func() bool {
		return backupCloud.peer("ogcp-backup-001", 10*time.Millisecond) != nil
	})

	stopApp(t, cancel, errCh)
}

// TestServerPortConflictFatal 端口冲突：server 启动失败必须迅速返回错误。
func TestServerPortConflictFatal(t *testing.T) {
	ports := freePorts(t, 4)
	// 提前占用 ceis 监听端口
	occupied, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", ports[0]))
	if err != nil {
		t.Fatalf("占用端口: %v", err)
	}
	defer func() { _ = occupied.Close() }()

	cancel, errCh := runApp(writeConfig(t, ports[0], ports[1], ports[2], ports[3]))
	defer cancel()

	select {
	case err := <-errCh:
		if err == nil {
			t.Fatal("端口冲突应返回错误")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("端口冲突后 app.Run 未返回")
	}
}
