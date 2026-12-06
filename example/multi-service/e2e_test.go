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

	ceispb "example.com/multi-service/apps/ceis/proto"
	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/gen/app"
	"example.com/multi-service/internal/gen/p"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// hub 是真实 TCP 起的云端参考实现（框架装配，非 mock）。
type hub struct {
	rt       *assembly.Runtime
	forwards atomic.Int64
}

func startHub(t *testing.T, name, addr string) *hub {
	t.Helper()
	h := &hub{}
	rt, err := assembly.Build(assembly.Config{
		Service:  assembly.ServiceConfig{Name: name, Role: "server", Addr: addr},
		Protocol: assembly.ProtocolConfig{Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}, assembly.Blueprint{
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
			ogcppb.CmdLoginReq: func(c *interaction.Context) error {
				c.Resp = &ogcppb.LoginAns{Ok: true}
				return nil
			},
			ogcppb.CmdForwardReq: func(c *interaction.Context) error {
				h.forwards.Add(1)
				c.Resp = &ogcppb.ForwardAns{Ok: true}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("build hub %s: %v", name, err)
	}
	if err := rt.Start(context.Background()); err != nil {
		t.Fatalf("start hub %s: %v", name, err)
	}
	h.rt = rt
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return h
}

// peer 等待指定身份的客户端上线。
func (h *hub) peer(want string, timeout time.Duration) *session.Peer {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, peer := range h.rt.Peers() {
			if peer.ClientID() == want {
				return peer
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	return nil
}

// control 云端下发控制指令。
func (h *hub) control(ctx context.Context, clientID, deviceID, cmd string) error {
	peer := h.peer(clientID, 3*time.Second)
	if peer == nil {
		return fmt.Errorf("peer %s not connected", clientID)
	}
	return h.rt.Egress().Call(ctx, peer, ogcppb.CmdControlReq,
		&ogcppb.ControlReq{RequestId: 1, DeviceId: deviceID, Cmd: cmd}, &ogcppb.ControlAns{})
}

// device 是真实 TCP 设备客户端（ceis 协议）。
type device struct {
	rt      *assembly.Runtime
	lastCmd atomic.Value
}

func startDevice(t *testing.T, ctx context.Context, addr string) *device {
	t.Helper()
	d := &device{}
	rt, err := assembly.Build(assembly.Config{
		Service:  assembly.ServiceConfig{Name: "device", Role: "client", Addr: addr, ClientID: "dev-1001"},
		Protocol: assembly.ProtocolConfig{Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}, assembly.Blueprint{
		Protocol:  ceispb.Protocol{},
		SetupPeer: ceispb.RegisterSeq,
		Handlers: map[uint32]interaction.Handler{
			ceispb.CmdCommandReq: func(c *interaction.Context) error {
				if req, ok := c.Req.(*ceispb.CommandReq); ok {
					d.lastCmd.Store(req.GetCmd())
					c.Resp = &ceispb.CommandAns{RequestId: req.GetRequestId(), Ok: true}
				}
				return nil
			},
		},
	})
	if err != nil {
		t.Fatalf("build device: %v", err)
	}
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start device: %v", err)
	}
	d.rt = rt
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return d
}

// login 登录 ceis。
func (d *device) login(ctx context.Context) error {
	return d.rt.Egress().Call(ctx, d.rt.ClientConn(), ceispb.CmdLoginReq,
		&ceispb.LoginReq{ClientId: "dev-1001"}, &ceispb.LoginAns{})
}

// report 请求应答上报。
func (d *device) report(ctx context.Context, payload string) (*ceispb.ReportAns, error) {
	ans := &ceispb.ReportAns{}
	err := d.rt.Egress().Call(ctx, d.rt.ClientConn(), ceispb.CmdReportReq,
		&ceispb.ReportReq{ClientId: "dev-1001", Kind: "status", Payload: payload}, ans)
	return ans, err
}

// notify 单向遥测（no_reply）。
func (d *device) notify(ctx context.Context, payload string) error {
	return d.rt.Egress().Send(ctx, d.rt.ClientConn(), ceispb.CmdNotifyReq,
		&ceispb.NotifyReq{ClientId: "dev-1001", Payload: payload})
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
func writeConfig(t *testing.T, ceisPort, cloudPort, backupPort int) string {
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
`, ceisPort, cloudPort, backupPort)
	path := filepath.Join(t.TempDir(), "prism.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func runApp(t *testing.T, cfgPath string) (context.CancelFunc, chan error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)
	go func() { errCh <- app.Run(ctx, app.WithConfigPath(cfgPath)) }()
	return cancel, errCh
}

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
	time.Sleep(30 * time.Millisecond) // 等 OnStart 后台循环收尾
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

// waitTCPReady 等待端口可连接。
func waitTCPReady(t *testing.T, addr string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if c, err := net.DialTimeout("tcp", addr, 30*time.Millisecond); err == nil {
			_ = c.Close()
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("端口未就绪: %s", addr)
}

// TestMultiServiceEndToEnd 主链路 + 跨服调用 + 派生实例隔离 + 优雅退出。
func TestMultiServiceEndToEnd(t *testing.T) {
	ports := freePorts(t, 3)
	ceisAddr := fmt.Sprintf("127.0.0.1:%d", ports[0])
	mainHub := startHub(t, "cloud-main", fmt.Sprintf("127.0.0.1:%d", ports[1]))
	backupHub := startHub(t, "cloud-backup", fmt.Sprintf("127.0.0.1:%d", ports[2]))

	cancel, errCh := runApp(t, writeConfig(t, ports[0], ports[1], ports[2]))
	defer cancel()
	waitTCPReady(t, ceisAddr, 3*time.Second)

	// 同协议多实例：各连各的云，互不串包
	waitFor(t, "双云登录", 3*time.Second, func() bool {
		return mainHub.peer("ogcp-001", 10*time.Millisecond) != nil &&
			backupHub.peer("ogcp-backup-001", 10*time.Millisecond) != nil
	})
	if mainHub.peer("ogcp-backup-001", 10*time.Millisecond) != nil {
		t.Fatal("主备云实例串包")
	}

	// 设备真实 TCP：登录 + 请求应答上报 + 单向遥测
	dev := startDevice(t, context.Background(), ceisAddr)
	if err := dev.login(context.Background()); err != nil {
		t.Fatalf("设备登录失败: %v", err)
	}
	ans, err := dev.report(context.Background(), `{"temp":21.5}`)
	if err != nil {
		t.Fatalf("设备上报失败: %v", err)
	}
	if ans.GetForwarded() != "ogcp" {
		t.Fatalf("上报应转发云，得到 %q", ans.GetForwarded())
	}
	if err := dev.notify(context.Background(), `{"beat":1}`); err != nil {
		t.Fatalf("单向遥测失败: %v", err)
	}

	// 跨服 API + 缓存
	waitFor(t, "缓存落库", 2*time.Second, func() bool {
		raw, ok := p.SvcCeis.API.LastReport("dev-1001")
		return ok && string(raw) == `{"temp":21.5}`
	})
	waitFor(t, "上报计数", 2*time.Second, func() bool { return p.SvcCeis.API.ReportCount("dev-1001") > 0 })
	waitFor(t, "主云收到转发", 2*time.Second, func() bool { return mainHub.forwards.Load() > 0 })

	// 云端控制 → ogcp → p.SvcCeis.API → 设备
	if err := mainHub.control(context.Background(), "ogcp-001", "dev-1001", "reboot"); err != nil {
		t.Fatalf("云端控制下发失败: %v", err)
	}
	waitFor(t, "设备收到指令", 2*time.Second, func() bool {
		v, _ := dev.lastCmd.Load().(string)
		return v == "reboot"
	})

	stopApp(t, cancel, errCh)
}

// TestColdStartBackupSelfHeals 备云冷启动断网：首次拨号失败不退出，稍后自愈。
func TestColdStartBackupSelfHeals(t *testing.T) {
	ports := freePorts(t, 3)
	mainHub := startHub(t, "cloud-main", fmt.Sprintf("127.0.0.1:%d", ports[1]))

	cancel, errCh := runApp(t, writeConfig(t, ports[0], ports[1], ports[2]))
	defer cancel()

	waitFor(t, "主云登录", 3*time.Second, func() bool {
		return mainHub.peer("ogcp-001", 10*time.Millisecond) != nil
	})
	waitTCPReady(t, fmt.Sprintf("127.0.0.1:%d", ports[0]), 3*time.Second)

	// 延迟拉起备云
	backupHub := startHub(t, "cloud-backup", fmt.Sprintf("127.0.0.1:%d", ports[2]))
	waitFor(t, "备云自动重连", 3*time.Second, func() bool {
		return backupHub.peer("ogcp-backup-001", 10*time.Millisecond) != nil
	})

	stopApp(t, cancel, errCh)
}

// TestPortConflictFatal 端口冲突：server 启动失败必须快速返回错误。
func TestPortConflictFatal(t *testing.T) {
	ports := freePorts(t, 3)
	occupied, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", ports[0]))
	if err != nil {
		t.Fatalf("占用端口: %v", err)
	}
	defer func() { _ = occupied.Close() }()

	cancel, errCh := runApp(t, writeConfig(t, ports[0], ports[1], ports[2]))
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
