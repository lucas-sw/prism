// Package telemetry 是环境遥测业务：采样判定、告警归集、节点状态。
package telemetry

import (
	"log/slog"
	"sync"

	server "example.com/agri-server/gen/agri/server"
	"example.com/agri-pb/agri"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// 环境阈值：农业场景的默认判据。
const (
	tempHighC     = 32.0
	tempLowC      = 12.0
	soilDryRatio  = 0.30
	co2HighPPM    = 1200
	lightHighLux  = 60000
)

// Handlers 实现 Telemetry 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service

	mu    sync.RWMutex
	latest map[string]*agri.SampleReq
	alarms map[string]int
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers {
	return &Handlers{
		Log:    log,
		Svc:    svc,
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

	action, dur := evaluate(req)
	h.Log.Info("业务: 环境采样",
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
	h.Log.Warn("业务: 告警",
		"node", req.NodeId, "code", req.Code, "level", req.Level, "value", req.Value)
	return nil
}

// NodeStatusReq 节点状态快照：单向。
func (h *Handlers) NodeStatusReq(c *interaction.Context, req *agri.NodeStatusReq) error {
	h.Log.Info("业务: 节点状态",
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
