// Package ogcp 是主云连接服务：登录主云、转发上报、接收云端控制。
package ogcp

import (
	"context"
	"log/slog"
	"time"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ogcp 业务逻辑。
type Service struct {
	Out ogcppb.ClientService
	// ClientID 是本实例登录主云使用的身份。
	ClientID string
}

// New 构造业务实例。
func New(out ogcppb.ClientService) *Service {
	s := &Service{Out: out, ClientID: "ogcp-001"}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 拨号完成后异步登录主云。
func (s *Service) OnStart(ctx context.Context) error {
	go login(ctx, s.Out, s.ClientID, p.Log)
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// ControlReq 主云下发控制：经 ceis 下发到设备。
func (s *Service) ControlReq(c *interaction.Context, req *ogcppb.ControlReq) (*ogcppb.ControlAns, error) {
	ok := false
	if p.SvcCeis != nil && req.GetDeviceId() != "" {
		if err := p.SvcCeis.API.SendToDevice(c.Ctx(), req.GetDeviceId(), req.GetCmd()); err == nil {
			ok = true
		}
	}
	if p.Log != nil {
		p.Log.Info("ogcp: 云端控制", "device", req.GetDeviceId(), "cmd", req.GetCmd(), "ok", ok)
	}
	return &ogcppb.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}

// login 重试登录直到成功或退出。
func login(ctx context.Context, out ogcppb.ClientService, id string, logger *slog.Logger) {
	for {
		if _, err := out.Session().LoginReq(ctx, &ogcppb.LoginReq{ClientId: id}); err == nil {
			if logger != nil {
				logger.Info("ogcp: 已登录主云", "client_id", id)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}
