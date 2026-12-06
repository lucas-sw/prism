// Package telemetry 是 OGCP 遥测组业务：计量、连接器批量状态、诊断日志。
package telemetry

import (
	"fmt"
	"log/slog"
	"sync"

	server "example.com/ogcp-server/gen/ogcp/server"
	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 TelemetryHandler。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service

	mu       sync.Mutex
	snapshot map[string]uint64 // cp -> 上次快照时间
	count    uint64
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers {
	return &Handlers{Log: log, Svc: svc, snapshot: map[string]uint64{}}
}

// ConnectorSnapshotReq 是定时单推：框架每 4s 触发一次，不等应答。
func (h *Handlers) ConnectorSnapshotReq(c *interaction.Context, req *ogcp.ConnectorSnapshotReq) error {
	h.mu.Lock()
	h.count++
	n := h.count
	prev := h.snapshot[c.ClientID]
	now := req.GetSnapshotAt().GetMillis()
	var gap uint64
	if prev > 0 && now > prev {
		gap = now - prev
	}
	h.snapshot[c.ClientID] = now
	h.mu.Unlock()

	idle, charging := 0, 0
	for _, x := range req.Connectors {
		switch x.GetStatus() {
		case ogcp.ConnectorStatus_CONNECTOR_CHARGING:
			charging++
		default:
			idle++
		}
	}

	h.Log.Info("业务: 定时快照",
		"cp", req.ChargePointId, "state", req.State.String(),
		"connectors", req.ConnectorCount, "idle", idle, "charging", charging,
		"interval", fmt.Sprintf("%dms", gap), "seq", n)
	return nil
}

func (h *Handlers) MeterValuesReq(c *interaction.Context, req *ogcp.MeterValuesReq) error {
	if s := req.Samples; len(s) > 0 {
		last := s[len(s)-1]
		h.Log.Info("业务: 计量上报", "cp", c.ClientID, "tx", req.TransactionId,
			"samples", len(s),
			"soc", fmt.Sprintf("%d%%", last.Soc),
			"power", fmt.Sprintf("%.1fkW", float64(last.PowerW)/1000),
			"energy", fmt.Sprintf("%.3fkWh", float64(last.EnergyWh)/1000))
		return nil
	}
	h.Log.Info("业务: 计量上报", "cp", c.ClientID, "tx", req.TransactionId, "samples", 0)
	return nil
}

func (h *Handlers) ConnectorStatusBatchReq(c *interaction.Context, req *ogcp.ConnectorStatusBatchReq) error {
	h.Log.Info("业务: 连接器批量状态", "cp", c.ClientID, "count", len(req.Connectors))
	return nil
}

func (h *Handlers) DiagnosticsLogReq(c *interaction.Context, req *ogcp.DiagnosticsLogReq) error {
	h.Log.Info("业务: 诊断日志", "cp", c.ClientID, "uploadId", req.UploadId, "bytes", len(req.LogText))
	return nil
}
