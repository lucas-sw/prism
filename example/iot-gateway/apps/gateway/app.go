// Package gateway 是设备接入网关：接收上报、写缓存、转发云端、上报指标。
package gateway

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"

	cloudpb "example.com/iot-gateway/apps/cloud/proto"
	gatewaypb "example.com/iot-gateway/apps/gateway/proto"
	"example.com/iot-gateway/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 gateway 业务逻辑。
type Service struct {
	Out gatewaypb.ServerService
	seq atomic.Uint32
}

// New 构造业务实例并注册入站处理。
func New(out gatewaypb.ServerService) *Service {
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

// LoginReq 设备登录；client_id 已由协议绑定。
func (s *Service) LoginReq(c *interaction.Context, req *gatewaypb.LoginReq) (*gatewaypb.LoginAns, error) {
	if p.Log != nil {
		p.Log.Info("gateway: 设备登录", "device", req.GetClientId())
	}
	return &gatewaypb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}

// ReportReq 设备上报：写缓存 → 转发云端 → 指标记账。
func (s *Service) ReportReq(c *interaction.Context, req *gatewaypb.ReportReq) (*gatewaypb.ReportAns, error) {
	dev := req.GetClientId()
	if dev == "" {
		dev = c.ClientID
	}
	s.store(dev, "report", req.GetPayload())

	forwarded := "none"
	if p.SvcCloud != nil {
		if _, err := p.SvcCloud.Out.Telemetry().ForwardReq(c.Ctx(), &cloudpb.ForwardReq{
			ClientId: dev, DeviceId: dev, Payload: req.GetPayload(),
		}); err == nil {
			forwarded = "cloud"
		} else {
			forwarded = "failed"
		}
	}
	if p.SvcMetrics != nil {
		p.SvcMetrics.API.RecordEvent("gateway")
	}
	return &gatewaypb.ReportAns{Ok: true, Forwarded: forwarded}, nil
}

// NotifyReq 单向遥测：不回应答，仅落缓存并记账。
func (s *Service) NotifyReq(c *interaction.Context, req *gatewaypb.NotifyReq) error {
	dev := req.GetClientId()
	if dev == "" {
		dev = c.ClientID
	}
	s.store(dev, "notify", req.GetPayload())
	if p.SvcMetrics != nil {
		p.SvcMetrics.API.RecordEvent("notify")
	}
	return nil
}

// SendToDevice 向设备下发指令（实现 p.GatewayAPI）。
func (s *Service) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	if deviceID == "" {
		return fmt.Errorf("gateway: empty device id")
	}
	if _, err := s.Out.To(deviceID).RemoteCmd().CommandReq(ctx, &gatewaypb.CommandReq{
		RequestId: s.seq.Add(1), DeviceId: deviceID, Cmd: cmd,
	}); err != nil {
		return fmt.Errorf("gateway: send to %s: %w", deviceID, err)
	}
	if p.SvcGateway != nil && p.SvcGateway.Cache != nil {
		p.SvcGateway.Cache.Set("cmd:"+deviceID, []byte(cmd))
	}
	return nil
}

// LastReport 返回设备最近一次上报（实现 p.GatewayAPI）。
func (s *Service) LastReport(deviceID string) ([]byte, bool) {
	if p.SvcGateway == nil || p.SvcGateway.Cache == nil {
		return nil, false
	}
	return p.SvcGateway.Cache.Get("report:" + deviceID)
}

// ReportCount 返回设备上报次数（实现 p.GatewayAPI）。
func (s *Service) ReportCount(deviceID string) int64 {
	if p.SvcGateway == nil || p.SvcGateway.Cache == nil {
		return 0
	}
	raw, ok := p.SvcGateway.Cache.Get("reports:" + deviceID)
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

// store 写入缓存并累加计数。
func (s *Service) store(dev, kind, payload string) {
	if p.SvcGateway == nil || p.SvcGateway.Cache == nil {
		return
	}
	p.SvcGateway.Cache.Set(kind+":"+dev, []byte(payload))
	key := "reports:" + dev
	n := s.ReportCount(dev) + 1
	p.SvcGateway.Cache.Set(key, []byte(strconv.FormatInt(n, 10)))

	// 首次见到的设备递增设备总数（供 metrics 统计）
	if _, seen := p.SvcGateway.Cache.Get("seen:" + dev); !seen {
		p.SvcGateway.Cache.Set("seen:"+dev, []byte("1"))
		total := int64(0)
		if raw, ok := p.SvcGateway.Cache.Get("devices_total"); ok {
			total, _ = strconv.ParseInt(string(raw), 10, 64)
		}
		p.SvcGateway.Cache.Set("devices_total", []byte(strconv.FormatInt(total+1, 10)))
	}
}

var _ p.GatewayAPI = (*Service)(nil)
