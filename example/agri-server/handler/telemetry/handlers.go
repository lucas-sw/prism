// Package telemetry 是环境遥测业务：采样判定、告警归集、节点状态。
package telemetry

import (
	appdb "example.com/agri-server/db"
	appp "example.com/agri-server/p"
	"sync"

	"example.com/agri-pb/agri"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// 环境阈值：农业场景的默认判据。
const (
	tempHighC    = 32.0
	tempLowC     = 12.0
	soilDryRatio = 0.30
	co2HighPPM   = 1200
	lightHighLux = 60000
)

// Handlers 实现 Telemetry 组接口。
type Handlers struct {
	mu     sync.RWMutex
	latest map[string]*agri.SampleReq
	alarms map[string]int
}

// New 构造业务实现。
func New() *Handlers {
	return &Handlers{
		latest: map[string]*agri.SampleReq{},
		alarms: map[string]int{},
	}
}

// Init 本组无周期任务字段，保留以对齐生成调用。
func (h *Handlers) Init() {}

// SampleReq 环境采样：判定是否触发调控，回执里直接告诉节点该做什么。
func (h *Handlers) SampleReq(c *interaction.Context, req *agri.SampleReq) (*agri.SampleAns, error) {
	h.mu.Lock()
	h.latest[req.NodeId] = req
	h.mu.Unlock()

	// 采样落库
	if _, err := appp.DB.Samples.Insert(c.Ctx(), &appdb.Samples{
		NodeId:       req.NodeId,
		TempC:        float64(req.TempC),
		Humidity:     float64(req.Humidity),
		SoilMoisture: float64(req.SoilMoisture),
		LightLux:     int64(req.LightLux),
		Co2Ppm:       int64(req.Co2Ppm),
		SampledAtMs:  int64(req.SampledAt.GetMillis()),
	}); err != nil {
		appp.Log.Warn("采样落库失败", "node", req.NodeId, "err", err)
	}

	action, dur := evaluate(req)
	appp.Log.Info("业务: 环境采样",
		"node", req.NodeId,
		"temp", req.TempC, "humidity", req.Humidity,
		"soil", req.SoilMoisture, "lux", req.LightLux, "co2", req.Co2Ppm,
		"action", action)
	return &agri.SampleAns{Action: action, DurationS: dur}, nil
}

// AlarmReq 告警上报：单向，只做归集与日志。
func (h *Handlers) AlarmReq(c *interaction.Context, req *agri.AlarmReq) error {
	h.mu.Lock()
	h.alarms[req.Code]++
	h.mu.Unlock()

	if _, err := appp.DB.Alarms.Insert(c.Ctx(), &appdb.Alarms{
		NodeId:       req.NodeId,
		Code:         req.Code,
		Level:        req.Level,
		Value:        float64(req.Value),
		HappenedAtMs: int64(req.HappenedAt.GetMillis()),
	}); err != nil {
		appp.Log.Warn("告警落库失败", "node", req.NodeId, "err", err)
	}
	appp.Log.Warn("业务: 告警",
		"node", req.NodeId, "code", req.Code, "level", req.Level, "value", req.Value)
	return nil
}

// NodeStatusReq 节点状态快照：单向。
func (h *Handlers) NodeStatusReq(c *interaction.Context, req *agri.NodeStatusReq) error {
	appp.Log.Info("业务: 节点状态",
		"node", req.NodeId, "online", req.Online,
		"battery", req.BatteryPercent, "signal", req.SignalDbm, "sensors_ok", req.SensorsOk)
	return nil
}

// Latest 返回某节点最近一次采样。
func (h *Handlers) Latest(nodeID string) (*agri.SampleReq, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	s, ok := h.latest[nodeID]
	return s, ok
}

// AlarmCounts 返回按告警码统计的次数。
func (h *Handlers) AlarmCounts() map[string]int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	out := make(map[string]int, len(h.alarms))
	for k, v := range h.alarms {
		out[k] = v
	}
	return out
}

// evaluate 根据采样值给出调控建议。
func evaluate(s *agri.SampleReq) (action string, dur uint32) {
	switch {
	case s.TempC >= tempHighC:
		return "ventilate", 120
	case s.TempC <= tempLowC:
		return "heat", 180
	case s.SoilMoisture <= soilDryRatio:
		return "irrigate", 90
	case s.Co2Ppm >= co2HighPPM:
		return "ventilate", 60
	default:
		return "none", 0
	}
}
