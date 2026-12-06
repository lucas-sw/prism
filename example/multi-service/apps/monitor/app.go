// Package monitor 是内部监控服务：事件计数与查询。
package monitor

import (
	"context"
	"strconv"

	"example.com/multi-service/apps/monitor/proto"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 monitor 业务逻辑。
type Service struct {
	Out monitorpb.ServerService
}

// New 构造业务实例。
func New(out monitorpb.ServerService) *Service {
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
func (s *Service) LoginReq(c *interaction.Context, req *monitorpb.LoginReq) (*monitorpb.LoginAns, error) {
	return &monitorpb.LoginAns{Ok: true}, nil
}

// QueryReq 查询事件计数与设备数（读 ceis 缓存 + 自身缓存）。
func (s *Service) QueryReq(c *interaction.Context, req *monitorpb.QueryReq) (*monitorpb.QueryAns, error) {
	src := req.GetSrc()
	if src == "" {
		src = "ceis"
	}
	var devices int64
	if p.SvcCeis != nil && p.SvcCeis.Cache != nil {
		for i := 1; i <= 8; i++ {
			if _, ok := p.SvcCeis.Cache.Get("dev:dev-00" + strconv.Itoa(i)); ok {
				devices++
			}
		}
	}
	return &monitorpb.QueryAns{Count: s.EventCount(src), Devices: devices}, nil
}

// RecordEvent 记录事件（实现 p.MonitorAPI）。
func (s *Service) RecordEvent(src string) {
	if p.SvcMonitor == nil || p.SvcMonitor.Cache == nil {
		return
	}
	n := s.EventCount(src) + 1
	p.SvcMonitor.Cache.Set("events:"+src, []byte(strconv.FormatInt(n, 10)))
}

// EventCount 返回事件计数（实现 p.MonitorAPI）。
func (s *Service) EventCount(src string) int64 {
	if p.SvcMonitor == nil || p.SvcMonitor.Cache == nil {
		return 0
	}
	raw, ok := p.SvcMonitor.Cache.Get("events:" + src)
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

var _ p.MonitorAPI = (*Service)(nil)
