// Package telemetry 是 OGCP 遥测组业务：计量、连接器批量状态、诊断日志。
package telemetry

import (
	"fmt"
	"log/slog"

	"example.com/ogcp-server/internal/pb/ogcp"
	"example.com/prism/pkg/interaction"
)

// Handlers 实现 TelemetryHandler。
type Handlers struct {
	Log *slog.Logger
}

// New 构造业务实现。
func New(log *slog.Logger) *Handlers { return &Handlers{Log: log} }

func (h *Handlers) MeterValuesReq(c *interaction.Context, req *ogcp.MeterValuesReq) error {
	if s := req.Samples; len(s) > 0 {
		last := s[len(s)-1]
		h.Log.Info("业务: 计量上报", "cp", c.DeviceID, "tx", req.TransactionId,
			"samples", len(s),
			"soc", fmt.Sprintf("%d%%", last.Soc),
			"power", fmt.Sprintf("%.1fkW", float64(last.PowerW)/1000),
			"energy", fmt.Sprintf("%.3fkWh", float64(last.EnergyWh)/1000))
		return nil
	}
	h.Log.Info("业务: 计量上报", "cp", c.DeviceID, "tx", req.TransactionId, "samples", 0)
	return nil
}

func (h *Handlers) ConnectorStatusBatchReq(c *interaction.Context, req *ogcp.ConnectorStatusBatchReq) error {
	h.Log.Info("业务: 连接器批量状态", "cp", c.DeviceID, "count", len(req.Connectors))
	return nil
}

func (h *Handlers) DiagnosticsLogReq(c *interaction.Context, req *ogcp.DiagnosticsLogReq) error {
	h.Log.Info("业务: 诊断日志", "cp", c.DeviceID, "uploadId", req.UploadId, "bytes", len(req.LogText))
	return nil
}
