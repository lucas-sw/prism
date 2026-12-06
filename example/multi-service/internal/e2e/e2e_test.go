package e2e_test

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	ogcpapi "example.com/multi-service/internal/api/ogcp"
	"example.com/multi-service/internal/app"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/assembly"
	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// cloud 是真实 TCP 起的主云/备云模拟端点（使用框架装配，非 mock）。
type cloud struct {
	rt       *assembly.Runtime
	forwards atomic.Int64
}

// startCloud 在 addr 上起一个真实 TCP 服务端。
func startCloud(t *testing.T, name, addr string) *cloud {
	t.Helper()
	c := &cloud{}
	cfg := assembly.Config{
		Service:  assembly.ServiceConfig{Name: name, Role: "server", Addr: addr},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}
	rt, err := assembly.Build(cfg, assembly.Blueprint{
		Protocol:  ogcpapi.Protocol{},
		SetupPeer: ogcpapi.RegisterSeq,
		LoginCmd:  ogcpapi.CmdLoginReq,
		LoginKey: func(m proto.Message) string {
			if r, ok := m.(*ogcpapi.LoginReq); ok {
				return r.GetClientId()
			}
			return ""
		},
		Handlers: map[uint32]interaction.Handler{
			// 登录回执：框架据此绑定连接身份
			ogcpapi.CmdLoginReq: func(ctx *interaction.Context) error {
				ctx.Resp = &ogcpapi.LoginAns{Ok: true}
				return nil
			},
			ogcpapi.CmdForwardReq: func(ctx *interaction.Context) error {
				c.forwards.Add(1)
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
	return c
}

// peerOf 等待某个客户端登录。
func (c *cloud) peerOf(t *testing.T, want string) bool {
	t.Helper()
	if p := c.peer(want, 15*time.Second); p != nil {
		return true
	}
	var ids []string
	for _, peer := range c.rt.Peers() {
		ids = append(ids, peer.ClientID())
	}
	t.Logf("cloud peers=%v want=%q", ids, want)
	return false
}

// peer 在超时内等待指定身份的连接。
func (c *cloud) peer(want string, timeout time.Duration) *session.Peer {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		for _, peer := range c.rt.Peers() {
			if peer.ClientID() == want {
				return peer
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil
}

// control 由云侧向客户端下发控制指令（服务端主动请求-应答）。
func (c *cloud) control(ctx context.Context, clientID, deviceID, cmd string) error {
	peer := c.peer(clientID, 15*time.Second)
	if peer == nil {
		return fmt.Errorf("peer %s not connected", clientID)
	}
	return c.rt.Egress().Call(ctx, peer, ogcpapi.CmdControlReq,
		&ogcpapi.ControlReq{RequestId: 7, DeviceId: deviceID, Cmd: cmd},
		&ogcpapi.ControlAns{})
}

func TestMultiServiceEndToEnd(t *testing.T) {
	// 动态分配端口，避免并行或连续运行时端口冲突
	ports := freePorts(t, 4)
	ceisPort, mainPort, backupPort, monitorPort := ports[0], ports[1], ports[2], ports[3]
	mainCloud := startCloud(t, "main-cloud", fmt.Sprintf("127.0.0.1:%d", mainPort))
	backupCloud := startCloud(t, "backup-cloud", fmt.Sprintf("127.0.0.1:%d", backupPort))

	cfgPath := writeConfig(t, ceisPort, mainPort, backupPort, monitorPort)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	runErr := make(chan error, 1)
	go func() { runErr <- app.Run(ctx, app.WithConfigPath(cfgPath)) }()

	// 等待全部服务上线：两个云各自看到自己的客户端（身份独立，不串包）
	if !mainCloud.peerOf(t, "ogcp-001") {
		t.Fatal("主云未见到 ogcp 客户端")
	}
	if !backupCloud.peerOf(t, "ogcp-backup-001") {
		t.Fatal("备云未见到 ogcp_backup 客户端")
	}
	if mainCloud.peerOf(t, "ogcp-backup-001") {
		t.Fatal("主备云客户端串包")
	}

	// 设备上报 → ceis 缓存 → 转发主云 → monitor 记账
	waitFor(t, "设备上报落缓存", func() bool {
		raw, ok := p.SvcCeis.API.LastStatus("dev-001")
		return ok && len(raw) > 0
	})
	waitFor(t, "主云收到转发", func() bool { return mainCloud.forwards.Load() > 0 })
	waitFor(t, "监控事件计数", func() bool { return p.SvcMonitor.API.EventCount("ceis") > 0 })

	// 主云下发控制：cloud → ogcp → ceis → device 全链路
	waitFor(t, "控制链路就绪", func() bool {
		return mainCloud.control(context.Background(), "ogcp-001", "dev-001", "reboot") == nil
	})

	waitFor(t, "设备收到指令", func() bool {
		return p.SvcMonitor.API.EventCount("ceis") > 0 && lastDeviceCmd() == "reboot"
	})

	// 故障隔离：备云下线不应影响主云与设备上报
	before := reportsCount()
	_ = backupCloud.rt.Shutdown(context.Background())
	waitFor(t, "备云下线后设备上报继续", func() bool { return reportsCount() > before })
	base := mainCloud.forwards.Load()
	waitFor(t, "主云仍收到转发", func() bool { return mainCloud.forwards.Load() > base })

	// 优雅退出
	cancel()
	select {
	case err := <-runErr:
		if err != nil {
			t.Fatalf("app.Run 应正常退出: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("app.Run 退出超时")
	}
}

// freePorts 一次性申请 n 个互不相同的空闲端口。
// 所有监听同时持有，避免关闭后端口被复用导致重复。
func freePorts(t *testing.T, n int) []int {
	t.Helper()
	listeners := make([]net.Listener, 0, n)
	ports := make([]int, 0, n)
	for i := 0; i < n; i++ {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("freePorts: %v", err)
		}
		listeners = append(listeners, l)
		ports = append(ports, l.Addr().(*net.TCPAddr).Port)
	}
	for _, l := range listeners {
		_ = l.Close()
	}
	return ports
}

// writeConfig 用动态端口写一份临时 prism.toml。
func writeConfig(t *testing.T, ceisPort, mainPort, backupPort, monitorPort int) string {
	t.Helper()
	content := fmt.Sprintf(`[log]
level = "warn"

[services.ceis]
listen = "127.0.0.1:%d"
timeout = 5
cache = "10m"
cache_max = 10000

[services.ogcp]
dial = "127.0.0.1:%d"
client_id = "ogcp-001"
reconnect = "300ms"
timeout = 5

[services.ogcp_backup]
proto = "ogcp"
dial = "127.0.0.1:%d"
client_id = "ogcp-backup-001"
reconnect = "300ms"
timeout = 5

[services.monitor]
listen = "127.0.0.1:%d"
timeout = 5
cache = "10m"

[services.device]
dial = "127.0.0.1:%d"
client_id = "dev-001"
reconnect = "300ms"
timeout = 5
`, ceisPort, mainPort, backupPort, monitorPort, ceisPort)
	path := filepath.Join(t.TempDir(), "prism.toml")
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitFor 轮询直到条件满足。
func waitFor(t *testing.T, name string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(30 * time.Millisecond)
	}
	t.Fatalf("等待超时: %s", name)
}

// lastDeviceCmd 读取设备最近收到的指令（通过跨服 API 暴露的缓存/状态）。
func lastDeviceCmd() string {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return ""
	}
	raw, ok := p.SvcCeis.Cache.Get("cmd:dev-001")
	if !ok {
		return ""
	}
	return string(raw)
}

// reportsCount 读取 ceis 记录的上报次数。
func reportsCount() int64 {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return 0
	}
	raw, ok := p.SvcCeis.Cache.Get("reports:dev-001")
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}
