// Package telemetry 是 ceis 的遥测分组业务实现：上报落地、计数与转发云端。
package telemetry

import (
	"context"
	"strconv"
	"sync"
	"time"

	ceisutils "example.com/multi-service/apps/ceis/utils"
	pb "example.com/multi-service/protocol/ceis"
	ogcppb "example.com/multi-service/protocol/ogcp"
	"example.com/multi-service/internal/gen/p"
)

// Service 是 telemetry 分组的业务实现。
//
// 互斥锁保护「读计数 → 写计数」的读改写，避免并发上报丢计数。
type Service struct {
	mu sync.Mutex
}

// New 构造业务实例。
func New() *Service { return &Service{} }

// ReportReq 处理设备上报：记录 → 转发云端 → 返回结果。
func (s *Service) ReportReq(ctx context.Context, req *pb.ReportReq) (*pb.ReportAns, error) {
	clientId, payload := req.GetClientId(), req.GetPayload()
	dev := s.record(clientId, ceisutils.ReportKey(clientId), payload)

	forwarded := "none"
	if p.SvcOgcp != nil {
		_, err := p.SvcOgcp.Out.Telemetry().ForwardReq(ctx, &ogcppb.ForwardReq{
			ClientId: dev, DeviceId: dev, Payload: payload,
		})
		if err == nil {
			forwarded = "ogcp"
		} else {
			forwarded = "failed"
		}
	}
	return &pb.ReportAns{Ok: true, Forwarded: forwarded}, nil
}

// NotifyReq 处理单向遥测：只记录，不回应答。
func (s *Service) NotifyReq(ctx context.Context, req *pb.NotifyReq) error {
	clientId, payload := req.GetClientId(), req.GetPayload()
	s.record(clientId, ceisutils.NotifyKey(clientId), payload)
	return nil
}

// record 记录一次上报或遥测，返回设备标识与该设备累计次数。
//
// 缓存不可用时静默跳过：业务不应因缓存未开启而失败。
func (s *Service) record(dev, kind, payload string) string {
	if dev == "" || p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return dev
	}
	c := p.SvcCeis.Cache

	s.mu.Lock()
	defer s.mu.Unlock()

	c.Set(kind, []byte(payload))
	c.Set(ceisutils.CountKey(dev), []byte(strconv.FormatInt(countOf(c, dev)+1, 10)))

	// 首次见到该设备时累加设备总数。
	if _, seen := c.Get("seen:" + dev); !seen {
		c.Set("seen:"+dev, []byte("1"))
		total := int64(0)
		if raw, ok := c.Get(ceisutils.DeviceCountKey()); ok {
			total, _ = strconv.ParseInt(string(raw), 10, 64)
		}
		c.Set(ceisutils.DeviceCountKey(), []byte(strconv.FormatInt(total+1, 10)))
	}
	return dev
}

// countOf 读取设备累计上报次数。
func countOf(c cacheRef, dev string) int64 {
	raw, ok := c.Get(ceisutils.CountKey(dev))
	if !ok {
		return 0
	}
	n, _ := strconv.ParseInt(string(raw), 10, 64)
	return n
}

// cacheRef 是本包用到的最小缓存能力（Set 带可变 TTL），便于测试替身。
type cacheRef interface {
	Get(string) ([]byte, bool)
	Set(string, []byte, ...time.Duration) bool
}

// LastReport 返回设备最近一次上报内容（供跨服契约使用）。
func (s *Service) LastReport(dev string) ([]byte, bool) {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return nil, false
	}
	return p.SvcCeis.Cache.Get(ceisutils.ReportKey(dev))
}

// ReportCount 返回设备累计上报次数（供跨服契约使用）。
func (s *Service) ReportCount(dev string) int64 {
	if p.SvcCeis == nil || p.SvcCeis.Cache == nil {
		return 0
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return countOf(p.SvcCeis.Cache, dev)
}
