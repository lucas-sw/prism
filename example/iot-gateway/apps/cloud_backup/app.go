// Package cloudbackup 是备云连接服务：与主云同协议，连接与状态独立。
package cloudbackup

import (
	"context"
	"log/slog"
	"time"

	cloudpb "example.com/iot-gateway/apps/cloud/proto"
	"example.com/iot-gateway/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 cloud_backup 业务逻辑。
type Service struct {
	Out      cloudpb.ClientService
	ClientID string
}

// New 构造业务实例。
func New(out cloudpb.ClientService) *Service {
	s := &Service{Out: out, ClientID: "cloud-backup-001"}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 拨号完成后异步登录备云（首次失败由重连循环自愈）。
func (s *Service) OnStart(ctx context.Context) error {
	go login(ctx, s.Out, s.ClientID, p.Log)
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// ControlReq 备云下发控制：同样可经 gateway 下发。
func (s *Service) ControlReq(c *interaction.Context, req *cloudpb.ControlReq) (*cloudpb.ControlAns, error) {
	ok := false
	if p.SvcGateway != nil && req.GetDeviceId() != "" {
		if err := p.SvcGateway.API.SendToDevice(c.Ctx(), req.GetDeviceId(), req.GetCmd()); err == nil {
			ok = true
		}
	}
	return &cloudpb.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}

// login 重试登录直到成功或退出。
func login(ctx context.Context, out cloudpb.ClientService, id string, logger *slog.Logger) {
	for {
		if _, err := out.Session().LoginReq(ctx, &cloudpb.LoginReq{ClientId: id}); err == nil {
			if logger != nil {
				logger.Info("cloud_backup: 已登录备云", "client_id", id)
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
