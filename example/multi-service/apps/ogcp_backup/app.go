// Package ogcpbackup 是备云连接服务：与主云同协议、连接与状态独立。
package ogcpbackup

import (
	"context"
	"log/slog"
	"time"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ogcp_backup 业务逻辑。
type Service struct {
	Out      ogcppb.ClientService
	ClientID string
}

// New 构造业务实例。
func New(out ogcppb.ClientService) *Service {
	s := &Service{Out: out, ClientID: "ogcp-backup-001"}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 拨号完成后异步登录备云（首次可能失败，由重连循环自愈）。
func (s *Service) OnStart(ctx context.Context) error {
	go login(ctx, s.Out, s.ClientID, p.Log)
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// ControlReq 备云下发控制：同样经 ceis 下发。
func (s *Service) ControlReq(c *interaction.Context, req *ogcppb.ControlReq) (*ogcppb.ControlAns, error) {
	ok := false
	if p.SvcCeis != nil && req.GetDeviceId() != "" {
		if err := p.SvcCeis.API.SendToDevice(c.Ctx(), req.GetDeviceId(), req.GetCmd()); err == nil {
			ok = true
		}
	}
	if p.Log != nil {
		p.Log.Info("ogcp_backup: 云端控制", "device", req.GetDeviceId(), "ok", ok)
	}
	return &ogcppb.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}

// login 重试登录直到成功或退出。
func login(ctx context.Context, out ogcppb.ClientService, id string, logger *slog.Logger) {
	for {
		if _, err := out.Session().LoginReq(ctx, &ogcppb.LoginReq{ClientId: id}); err == nil {
			if logger != nil {
				logger.Info("ogcp_backup: 已登录备云", "client_id", id)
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
