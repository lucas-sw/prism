// Package monitor 是内部监控服务：事件计数、查询接口。
package monitor

import (
	"context"
	"strconv"

	monitorapi "example.com/multi-service/internal/api/monitor"
	"example.com/multi-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 monitor 业务逻辑。
type Service struct {
	Out monitorapi.ServerService
}

// New 构造业务实例并注册入站处理。
func New(out monitorapi.ServerService) *Service {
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

// LoginReq 客户端登录（供查询端接入）。
func (s *Service) LoginReq(c *interaction.Context, req *monitorapi.LoginReq) (*monitorapi.LoginAns, error) {
	return &monitorapi.LoginAns{Ok: true}, nil
}

// QueryReq 查询某来源事件数，并附带 CEIS 缓存中的设备数。
func (s *Service) QueryReq(c *interaction.Context, req *monitorapi.QueryReq) (*monitorapi.QueryAns, error) {
	src := req.GetSrc()
	if src == "" {
		src = "ceis"
	}
	devices := int64(0)
	if p.SvcCeis != nil && p.SvcCeis.Cache != nil {
		// 从 ceis 缓存里数设备键
		for i := 1; i <= 64; i++ {
			if p.SvcCeis.Cache.Has("dev:dev-" + pad(i)) {
				devices++
			}
		}
	}
	return &monitorapi.QueryAns{Count: s.EventCount(src), Devices: devices}, nil
}

// RecordEvent 记录一次事件（实现 p.MonitorAPI）。
func (s *Service) RecordEvent(src string) {
	if p.SvcMonitor.Cache == nil {
		return
	}
	n := s.EventCount(src) + 1
	p.SvcMonitor.Cache.Set("events:"+src, []byte(strconv.FormatInt(n, 10)))
}

// EventCount 返回事件计数（实现 p.MonitorAPI）。
func (s *Service) EventCount(src string) int64 {
	if p.SvcMonitor.Cache == nil {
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

// pad 把 1 补成 3 位，用于生成 dev-001 这类键。
func pad(n int) string {
	if n < 10 {
		return "00" + strconv.Itoa(n)
	}
	if n < 100 {
		return "0" + strconv.Itoa(n)
	}
	return strconv.Itoa(n)
}
