// Package ceis 是设备接入服务：接收上报、写缓存、转发主云、上报监控。
package ceis

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"

	"example.com/multi-service/apps/ceis/proto"
	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ceis 业务逻辑。
type Service struct {
	Out ceispb.ServerService
	seq atomic.Uint32
}

// New 构造业务实例：注册登录与上报处理。
func New(out ceispb.ServerService) *Service {
	s := &Service{Out: out}
	out.RegisterSessionHandler(s)
	out.RegisterTelemetryHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// LoginReq 设备登录。
func (s *Service) LoginReq(c *interaction.Context, req *ceispb.LoginReq) (*ceispb.LoginAns, error) {
	if p.Log != nil {
		p.Log.Info("ceis: 设备登录", "device", req.GetClientId())
	}
	return &ceispb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}

// ReportReq 设备上报：缓存 → 转发主云 → 监控记账。
func (s *Service) ReportReq(c *interaction.Context, req *ceispb.ReportReq) (*ceispb.ReportAns, error) {
	dev := req.GetClientId()
	if dev == "" {
		dev = c.ClientID
	}
	if p.SvcCeis.Cache != nil {
		p.SvcCeis.Cache.Set("dev:"+dev, []byte(req.GetPayload()))
		next := s.ReportCount(dev) + 1
		p.SvcCeis.Cache.Set("reports:"+dev, []byte(strconv.FormatInt(next, 10)))
	}

	forwarded := "none"
	if p.SvcOgcp != nil {
		if _, err := p.SvcOgcp.Out.Telemetry().ForwardReq(c.Ctx(), &ogcppb.ForwardReq{
			ClientId: dev, DeviceId: dev, Payload: req.GetPayload(),
		}); err == nil {
			forwarded = "ogcp"
		} else {
			forwarded = "failed"
		}
	}
	if p.SvcMonitor != nil {
		p.SvcMonitor.API.RecordEvent("ceis")
	}
	return &ceispb.ReportAns{Ok: true, Forwarded: forwarded}, nil
}

// SendToDevice 向设备下发指令（实现 p.CeisAPI）。
func (s *Service) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	if deviceID == "" {
		return fmt.Errorf("ceis: empty device id")
	}
	if _, err := s.Out.To(deviceID).RemoteCmd().CommandReq(ctx, &ceispb.CommandReq{
		RequestId: s.seq.Add(1), DeviceId: deviceID, Cmd: cmd,
	}); err != nil {
		return fmt.Errorf("ceis: send to %s: %w", deviceID, err)
	}
	if p.SvcCeis.Cache != nil {
		p.SvcCeis.Cache.Set("cmd:"+deviceID, []byte(cmd))
	}
	return nil
}

// LastStatus 返回设备最近上报（实现 p.CeisAPI）。
func (s *Service) LastStatus(deviceID string) ([]byte, bool) {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return nil, false
	}
	return p.SvcCeis.Cache.Get("dev:" + deviceID)
}

// ReportCount 返回设备上报次数（实现 p.CeisAPI）。
func (s *Service) ReportCount(deviceID string) int64 {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return 0
	}
	raw, ok := p.SvcCeis.Cache.Get("reports:" + deviceID)
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

var _ p.CeisAPI = (*Service)(nil)
