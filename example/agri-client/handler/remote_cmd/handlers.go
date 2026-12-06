// Package remote_cmd 是大棚节点响应云端下发：执行器控制与快照上报。
package remote_cmd

import (
	"log/slog"

	client "example.com/agri-client/gen/agri/client"
	"example.com/agri-client/handler/telemetry"
	"example.com/agri-pb/agri"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 RemoteCmd 组接口。
type Handlers struct {
	Log     *slog.Logger
	Svc     client.Service
	Sensor  *telemetry.Sensor

	actuators map[string]bool
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers {
	return &Handlers{Log: log, Svc: svc, actuators: map[string]bool{}}
}

// ActuatorReq 云端下发执行器开关。
func (h *Handlers) ActuatorReq(c *interaction.Context, req *agri.ActuatorReq) (*agri.ActuatorAns, error) {
	name := req.GetActuator()
	if h.actuators == nil {
		h.actuators = map[string]bool{}
	}

	switch name {
	case "irrigate", "ventilator", "heater":
	default:
		return &agri.ActuatorAns{
			RequestId: req.GetRequestId(), Ok: false, State: "unknown_actuator",
		}, nil
	}

	h.actuators[name] = req.GetOn()
	if req.GetOn() && name == "irrigate" && h.Sensor != nil {
		h.Sensor.Irrigate(req.GetDurationS())
	}

	state := "off"
	if req.GetOn() {
		state = "on"
	}
	h.Log.Info("业务: 执行器指令", "actuator", name, "on", req.GetOn(), "duration_s", req.GetDurationS())
	return &agri.ActuatorAns{RequestId: req.GetRequestId(), Ok: true, State: state}, nil
}

// SnapshotReq 云端主动取数：返回节点当前真实读数。
func (h *Handlers) SnapshotReq(c *interaction.Context, req *agri.SnapshotReq) (*agri.SnapshotAns, error) {
	if h.Sensor == nil {
		return &agri.SnapshotAns{RequestId: req.GetRequestId()}, nil
	}
	tempC, hum, soil, lux, co2, _ := h.Sensor.Reading()
	return &agri.SnapshotAns{
		RequestId:    req.GetRequestId(),
		TempC:        float32(int(tempC*100)) / 100,
		Humidity:     float32(int(hum*100)) / 100,
		SoilMoisture: float32(int(soil*100)) / 100,
		LightLux:     lux,
		Co2Ppm:       co2,
		ReportedAt:   &agri.Timestamp{Millis: uint64(0)},
	}, nil
}
