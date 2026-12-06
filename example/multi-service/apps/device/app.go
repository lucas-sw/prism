// Package device 是模拟设备：登录 CEIS、周期上报、响应云端指令。
package device

import (
	"context"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	devicepb "example.com/multi-service/apps/device/proto"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 device 业务逻辑。
type Service struct {
	Out      devicepb.ClientService
	ClientID string

	reports atomic.Int64
	lastCmd atomic.Value
}

// New 构造业务实例。
func New(out devicepb.ClientService) *Service {
	s := &Service{Out: out, ClientID: "dev-001"}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 拨号完成后异步登录并开始周期上报。
func (s *Service) OnStart(ctx context.Context) error {
	go s.run(ctx, p.Log)
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// Reports 返回上报次数。
func (s *Service) Reports() int64 { return s.reports.Load() }

// LastCmd 返回最近收到的云端指令。
func (s *Service) LastCmd() string {
	if v, ok := s.lastCmd.Load().(string); ok {
		return v
	}
	return ""
}

// CommandReq 云端下发指令。
func (s *Service) CommandReq(c *interaction.Context, req *devicepb.CommandReq) (*devicepb.CommandAns, error) {
	s.lastCmd.Store(req.GetCmd())
	if p.Log != nil {
		p.Log.Info("device: 收到指令", "cmd", req.GetCmd())
	}
	return &devicepb.CommandAns{RequestId: req.GetRequestId(), Ok: true}, nil
}

// run 登录成功后周期上报。
func (s *Service) run(ctx context.Context, logger *slog.Logger) {
	if !s.login(ctx, logger) {
		return
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		n := s.reports.Add(1)
		if _, err := s.Out.Telemetry().ReportReq(ctx, &devicepb.ReportReq{
			ClientId: s.ClientID, Kind: "status",
			Payload: fmt.Sprintf(`{"seq":%d}`, n),
		}); err != nil && logger != nil {
			logger.Warn("device: 上报失败", "err", err)
		}
	}
}

// login 重试登录直到成功或退出。
func (s *Service) login(ctx context.Context, logger *slog.Logger) bool {
	for {
		if _, err := s.Out.Session().LoginReq(ctx, &devicepb.LoginReq{ClientId: s.ClientID}); err == nil {
			if logger != nil {
				logger.Info("device: 已登录 CEIS")
			}
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}
