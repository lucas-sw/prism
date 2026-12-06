// Package ogcpbackup 是备云连接服务：与主云实例同协议、连接与状态互相独立。
package ogcpbackup

import (
	"context"
	"time"

	ogcpapi "example.com/multi-service/internal/api/ogcp"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ogcp_backup 的业务逻辑。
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

// OnStart 异步登录备云。
func (s *Service) OnStart(ctx context.Context) error {
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(100 * time.Millisecond):
			}
			if _, err := s.Out.Session().LoginReq(ctx, &ogcpapi.LoginReq{ClientId: "ogcp-backup-001"}); err == nil {
				if p.Log != nil {
					p.Log.Info("ogcp_backup: 已登录备云")
				}
				return
			}
		}
	}()
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// ControlReq 备云下发控制：同样可转交 ceis 下发。
func (s *Service) ControlReq(c *interaction.Context, req *ogcpapi.ControlReq) (*ogcpapi.ControlAns, error) {
	ok := false
	if p.SvcCeis != nil && req.GetDeviceId() != "" {
		if err := p.SvcCeis.API.SendToDevice(c.Ctx(), req.GetDeviceId(), req.GetCmd()); err == nil {
			ok = true
		}
	}
	if p.Log != nil {
		p.Log.Info("ogcp_backup: 收到控制指令", "device", req.GetDeviceId(), "ok", ok)
	}
	return &ogcpapi.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}
