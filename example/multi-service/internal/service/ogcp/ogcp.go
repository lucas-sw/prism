// Package ogcp 是主云连接服务：登录主云、转发上报、接收云端控制。
package ogcp

import (
	"context"
	"time"

	ogcpapi "example.com/multi-service/internal/api/ogcp"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ogcp 业务逻辑。
type Service struct {
	Out ogcpapi.ClientService
}

// New 构造业务实例并注册入站处理。
func New(out ogcpapi.ClientService) *Service {
	s := &Service{Out: out}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回已注册的入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 连接建立后异步登录主云（客户端在 Start 时才拨号）。
func (s *Service) OnStart(ctx context.Context) error {
	go loginLoop(ctx, s.Out, "ogcp-001")
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// ControlReq 主云下发控制：转交 ceis 下发给目标设备。
func (s *Service) ControlReq(c *interaction.Context, req *ogcpapi.ControlReq) (*ogcpapi.ControlAns, error) {
	ok := false
	dev := req.GetDeviceId()
	if p.SvcCeis != nil && dev != "" {
		if err := p.SvcCeis.API.SendToDevice(c.Ctx(), dev, req.GetCmd()); err == nil {
			ok = true
		}
	}
	if p.Log != nil {
		p.Log.Info("ogcp: 收到控制指令", "device", dev, "cmd", req.GetCmd(), "ok", ok)
	}
	return &ogcpapi.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}

// loginLoop 重试登录直到成功或退出。
func loginLoop(ctx context.Context, out ogcpapi.ClientService, id string) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
		if _, err := out.Session().LoginReq(ctx, &ogcpapi.LoginReq{ClientId: id}); err == nil {
			if p.Log != nil {
				p.Log.Info("ogcp: 已登录主云", "client_id", id)
			}
			return
		}
	}
}
