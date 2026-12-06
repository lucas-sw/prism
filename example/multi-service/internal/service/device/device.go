// Package device 是模拟设备：登录 CEIS、周期上报、响应云端指令。
package device

import (
	"context"
	"fmt"
	"sync/atomic"
	"time"

	deviceapi "example.com/multi-service/internal/api/device"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 device 业务逻辑。
type Service struct {
	Out deviceapi.ClientService

	seq     atomic.Uint32
	reports atomic.Int64
	lastCmd atomic.Value // string
}

// New 构造业务实例并注册入站处理。
func New(out deviceapi.ClientService) *Service {
	s := &Service{Out: out}
	out.RegisterRemoteCmdHandler(s)
	return s
}

// Handlers 返回已注册的入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 连接建立后登录并周期上报（客户端在 Start 时才拨号）。
func (s *Service) OnStart(ctx context.Context) error {
	go s.run(ctx)
	return nil
}

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// Reports 返回已上报次数。
func (s *Service) Reports() int64 { return s.reports.Load() }

// LastCmd 返回最近收到的云端指令。
func (s *Service) LastCmd() string {
	if v, ok := s.lastCmd.Load().(string); ok {
		return v
	}
	return ""
}

// CommandReq 云端下发指令：记录并回执。
func (s *Service) CommandReq(c *interaction.Context, req *deviceapi.CommandReq) (*deviceapi.CommandAns, error) {
	s.lastCmd.Store(req.GetCmd())
	if p.Log != nil {
		p.Log.Info("device: 收到云端指令", "cmd", req.GetCmd())
	}
	return &deviceapi.CommandAns{RequestId: req.GetRequestId(), Ok: true}, nil
}

// run 登录后每 200ms 上报一次状态。
func (s *Service) run(ctx context.Context) {
	if !s.login(ctx) {
		return
	}
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		s.report(ctx)
	}
}

// login 重试登录直到成功或退出。
func (s *Service) login(ctx context.Context) bool {
	for {
		if _, err := s.Out.Session().LoginReq(ctx, &deviceapi.LoginReq{ClientId: "dev-001"}); err == nil {
			if p.Log != nil {
				p.Log.Info("device: 已登录 CEIS")
			}
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
}

// report 上报一次状态。
func (s *Service) report(ctx context.Context) {
	n := s.reports.Add(1)
	_, err := s.Out.Telemetry().ReportReq(ctx, &deviceapi.ReportReq{
		ClientId: "dev-001",
		Kind:     "status",
		Payload:  fmt.Sprintf(`{"seq":%d,"ok":true}`, n),
	})
	if err != nil && p.Log != nil {
		p.Log.Warn("device: 上报失败", "err", err)
	}
}
