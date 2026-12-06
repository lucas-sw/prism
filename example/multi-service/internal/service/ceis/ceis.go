// Package ceis 是设备接入服务：接收设备上报、写入缓存、转发主云并记账。
package ceis

import (
	"context"
	"fmt"
	"strconv"
	"sync/atomic"

	ceisapi "example.com/multi-service/internal/api/ceis"
	ogcpapi "example.com/multi-service/internal/api/ogcp"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 ceis 业务逻辑。
type Service struct {
	Out ceisapi.ServerService
	seq atomic.Uint32
}

// New 构造业务实例：注册入站处理（登录 + 设备上报）。
func New(out ceisapi.ServerService) *Service {
	s := &Service{Out: out}
	out.RegisterSessionHandler(s)
	out.RegisterTelemetryHandler(s)
	return s
}

// Handlers 返回已注册的入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// LoginReq 设备登录（client_id 已由协议绑定为连接身份）。
func (s *Service) LoginReq(c *interaction.Context, req *ceisapi.LoginReq) (*ceisapi.LoginAns, error) {
	if p.Log != nil {
		p.Log.Info("ceis: 设备登录", "device", c.ClientID)
	}
	return &ceisapi.LoginAns{Ok: true, HeartbeatS: 5}, nil
}

// ReportReq 设备状态上报：写缓存 → 转发主云 → 监控记账。
func (s *Service) ReportReq(c *interaction.Context, req *ceisapi.ReportReq) (*ceisapi.ReportAns, error) {
	dev := req.GetClientId()
	if dev == "" {
		dev = c.ClientID
	}

	if p.SvcCeis.Cache != nil {
		p.SvcCeis.Cache.Set("dev:"+dev, []byte(req.GetPayload()))
		// 上报计数，供监控/测试观测
		n := int64(0)
		if raw, ok := p.SvcCeis.Cache.Get("reports:" + dev); ok {
			n, _ = strconv.ParseInt(string(raw), 10, 64)
		}
		n++
		p.SvcCeis.Cache.Set("reports:"+dev, []byte(strconv.FormatInt(n, 10)))
	}

	forwarded := "none"
	if p.SvcOgcp != nil {
		_, err := p.SvcOgcp.Out.Telemetry().ForwardReq(c.Ctx(), &ogcpapi.ForwardReq{
			ClientId: dev,
			DeviceId: dev,
			Payload:  req.GetPayload(),
		})
		if err != nil {
			forwarded = "failed"
		} else {
			forwarded = "ogcp"
		}
	}

	if p.SvcMonitor != nil {
		p.SvcMonitor.API.RecordEvent("ceis")
	}

	if p.Log != nil {
		p.Log.Info("ceis: 设备上报", "device", dev, "kind", req.GetKind(), "forwarded", forwarded)
	}
	return &ceisapi.ReportAns{Ok: true, Forwarded: forwarded}, nil
}

// SendToDevice 向设备下发指令（实现 p.CeisAPI）。
func (s *Service) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	if deviceID == "" {
		return fmt.Errorf("ceis: empty device id")
	}
	_, err := s.Out.To(deviceID).RemoteCmd().CommandReq(ctx, &ceisapi.CommandReq{
		RequestId: s.seq.Add(1),
		DeviceId:  deviceID,
		Cmd:       cmd,
	})
	if err != nil {
		return fmt.Errorf("ceis: send to device %s: %w", deviceID, err)
	}
	if p.SvcCeis.Cache != nil {
		p.SvcCeis.Cache.Set("cmd:"+deviceID, []byte(cmd))
	}
	return nil
}

// LastStatus 返回设备最近一次上报（实现 p.CeisAPI）。
func (s *Service) LastStatus(deviceID string) ([]byte, bool) {
	if p.SvcCeis.Cache == nil {
		return nil, false
	}
	return p.SvcCeis.Cache.Get("dev:" + deviceID)
}

var _ p.CeisAPI = (*Service)(nil)
