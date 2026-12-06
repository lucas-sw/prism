// Package telemetry 是大棚节点遥测：环境采样、告警、状态上报。
package telemetry

import (
	"context"
	"log/slog"
	"math"
	"math/rand"
	"sync"
	"time"

	client "example.com/agri-client/gen/agri/client"
	"example.com/agri-pb/agri"
)

// 农业阈值，与云端口径保持一致。
const (
	soilDry     = 0.30
	tempHighC   = 32.0
	co2HighPPM  = 1200
)

// Sensor 是节点本地的环境模拟器：温湿度、土壤、光照、CO2。
// 真实项目中这里换成驱动读数，业务代码形态不变。
type Sensor struct {
	mu       sync.RWMutex
	tempC    float64
	humidity float64
	soil     float64
	lux      uint32
	co2      uint32
	battery  uint32
	irrigating bool
	lastTick time.Time
}

// NewSensor 以合理初值启动模拟器。
func NewSensor() *Sensor {
	return &Sensor{
		tempC: 24, humidity: 0.62, soil: 0.55,
		lux: 32000, co2: 620, battery: 92,
		lastTick: time.Now(),
	}
}

// Tick 推进一次环境演化（昼夜、蒸发、蒸腾）。
func (s *Sensor) Tick() {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	dt := now.Sub(s.lastTick).Seconds()
	s.lastTick = now

	// 昼夜循环：以 24 小时为周期，用当前时刻的小时数近似
	hour := float64(now.Hour()) + float64(now.Minute())/60
	dayFactor := math.Sin((hour/24*2*math.Pi) - math.Pi/2) // -1..1
	targetTemp := 22 + 10*dayFactor

	s.tempC += (targetTemp - s.tempC) * 0.06
	s.tempC += jitter(0.15)

	// 土壤蒸发：温度越高蒸发越快；灌溉时补充
	s.soil -= 0.0009 * (s.tempC / 22) * dt
	if s.irrigating {
		s.soil += 0.02 * dt
		if s.soil >= 0.75 {
			s.irrigating = false
		}
	}
	s.soil = clamp(s.soil, 0.05, 0.95)

	s.humidity = clamp(s.humidity+ (s.soil*0.5-s.humidity)*0.05 + jitter(0.01), 0.25, 0.98)

	baseLux := 42000 * (dayFactor + 1) / 2
	s.lux = uint32(clamp(baseLux+jitter(2500), 0, 90000))

	s.co2 = uint32(clamp(float64(s.co2)+(900-float64(s.co2))*0.03+jitter(40), 350, 2400))

	// 电量缓慢消耗
	if rand.Float64() < 0.05 && s.battery > 5 {
		s.battery--
	}
}

// Irrigate 打开灌溉阀若干秒。
func (s *Sensor) Irrigate(seconds uint32) {
	s.mu.Lock()
	s.irrigating = true
	s.mu.Unlock()
	go func() {
		time.Sleep(time.Duration(seconds) * time.Second)
		s.mu.Lock()
		s.irrigating = false
		s.mu.Unlock()
	}()
}

// Reading 返回当前读数快照。
func (s *Sensor) Reading() (tempC, humidity, soil float64, lux, co2, battery uint32) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.tempC, s.humidity, s.soil, s.lux, s.co2, s.battery
}

// Handlers 实现 Telemetry 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service

	ClientID string
	Sensor   *Sensor

	mu      sync.Mutex
	lastAlarm map[string]time.Time
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers {
	return &Handlers{
		Log: log, Svc: svc, Sensor: NewSensor(),
		lastAlarm: map[string]time.Time{},
	}
}

// Init 周期任务初始化：重置传感器时间基准。
func (h *Handlers) Init() {
	if h.Sensor == nil {
		h.Sensor = NewSensor()
	}
	h.Sensor.Tick()
}

// BuildSampleReq 构造本轮环境采样（带回执，云端会返回调控建议）。
func (h *Handlers) BuildSampleReq(ctx context.Context) (*agri.SampleReq, error) {
	if h.ClientID == "" || h.Sensor == nil {
		return nil, nil
	}
	h.Sensor.Tick()
	tempC, hum, soil, lux, co2, _ := h.Sensor.Reading()
	return &agri.SampleReq{
		NodeId:       h.ClientID,
		TempC:        round2(tempC),
		Humidity:     round2(hum),
		SoilMoisture: round2(soil),
		LightLux:     lux,
		Co2Ppm:       co2,
		SampledAt:    now(),
	}, nil
}

// OnSampleAns 采样回执：执行云端下发的调控建议。
func (h *Handlers) OnSampleAns(ctx context.Context, ans *agri.SampleAns, err error) {
	if err != nil {
		h.Log.Warn("采样上报失败", "err", err)
		return
	}
	switch ans.GetAction() {
	case "irrigate":
		h.Sensor.Irrigate(ans.GetDurationS())
		h.Log.Info("本地执行: 灌溉", "duration_s", ans.GetDurationS())
	case "ventilate":
		h.Log.Info("本地执行: 通风", "duration_s", ans.GetDurationS())
	case "heat":
		h.Log.Info("本地执行: 加温", "duration_s", ans.GetDurationS())
	}
}

// BuildNodeStatusReq 构造节点状态快照（单向）。
func (h *Handlers) BuildNodeStatusReq(ctx context.Context) (*agri.NodeStatusReq, error) {
	if h.ClientID == "" || h.Sensor == nil {
		return nil, nil
	}
	_, _, _, _, _, battery := h.Sensor.Reading()
	return &agri.NodeStatusReq{
		NodeId:         h.ClientID,
		Online:         true,
		BatteryPercent: battery,
		SignalDbm:      uint32(60 + rand.Intn(30)),
		SensorsOk:      5,
		SnapshotAt:     now(),
	}, nil
}

// Alarm 供业务事件触发告警上报（单向、单独推送）。
func (h *Handlers) Alarm(ctx context.Context, code, level string, value float32) error {
	if h.ClientID == "" {
		return nil
	}
	h.mu.Lock()
	last := h.lastAlarm[code]
	if time.Since(last) < 30*time.Second {
		h.mu.Unlock()
		return nil // 同码 30s 内不重复上报
	}
	h.lastAlarm[code] = time.Now()
	h.mu.Unlock()

	return h.Svc.Telemetry().AlarmReq(ctx, &agri.AlarmReq{
		NodeId:      h.ClientID,
		Code:        code,
		Level:       level,
		Value:       value,
		HappenedAt:  now(),
	})
}

// AutoAlarm 依据当前读数自动产生告警（由外部仿真循环调用）。
func (h *Handlers) AutoAlarm(ctx context.Context) {
	tempC, _, soil, _, co2, _ := h.Sensor.Reading()
	switch {
	case tempC >= tempHighC:
		_ = h.Alarm(ctx, "TEMP_HIGH", "CRITICAL", float32(tempC))
	case soil <= soilDry:
		_ = h.Alarm(ctx, "SOIL_DRY", "WARN", float32(soil))
	case co2 >= co2HighPPM:
		_ = h.Alarm(ctx, "CO2_HIGH", "WARN", float32(co2))
	}
}

func jitter(scale float64) float64 { return (rand.Float64() - 0.5) * 2 * scale }
func clamp(v, lo, hi float64) float64 {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
func round2(v float64) float32 { return float32(math.Round(v*100) / 100) }
func now() *agri.Timestamp     { return &agri.Timestamp{Millis: uint64(time.Now().UnixMilli())} }
