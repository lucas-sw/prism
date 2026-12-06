// Package metrics 是指标服务：事件计数与查询。
package metrics

import (
	"context"
	"strconv"

	metricspb "example.com/iot-gateway/apps/metrics/proto"
	"example.com/iot-gateway/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 metrics 业务逻辑。
type Service struct {
	Out metricspb.ServerService
}

// New 构造业务实例。
func New(out metricspb.ServerService) *Service {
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

// LoginReq 查询端登录。
func (s *Service) LoginReq(c *interaction.Context, req *metricspb.LoginReq) (*metricspb.LoginAns, error) {
	return &metricspb.LoginAns{Ok: true}, nil
}

// QueryReq 查询事件计数与在线设备数（读 gateway 缓存 + 自身缓存）。
func (s *Service) QueryReq(c *interaction.Context, req *metricspb.QueryReq) (*metricspb.QueryAns, error) {
	src := req.GetSrc()
	if src == "" {
		src = "gateway"
	}
	return &metricspb.QueryAns{Count: s.EventCount(src), Devices: s.deviceCount()}, nil
}

// RecordEvent 记录一次事件（实现 p.MetricsAPI）。
func (s *Service) RecordEvent(src string) {
	if p.SvcMetrics == nil || p.SvcMetrics.Cache == nil {
		return
	}
	n := s.EventCount(src) + 1
	p.SvcMetrics.Cache.Set("events:"+src, []byte(strconv.FormatInt(n, 10)))
}

// EventCount 返回事件计数（实现 p.MetricsAPI）。
func (s *Service) EventCount(src string) int64 {
	if p.SvcMetrics == nil || p.SvcMetrics.Cache == nil {
		return 0
	}
	raw, ok := p.SvcMetrics.Cache.Get("events:" + src)
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

// deviceCount 读取 gateway 缓存中的设备总数。
func (s *Service) deviceCount() int64 {
	if p.SvcGateway == nil || p.SvcGateway.Cache == nil {
		return 0
	}
	raw, ok := p.SvcGateway.Cache.Get("devices_total")
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

var _ p.MetricsAPI = (*Service)(nil)
