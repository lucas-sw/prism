// Package telemetry 是 telemetry 组的业务实现。
package telemetry

import (
	"context"
	"log/slog"
	"time"

	client "example.com/ogcp-client/gen/ogcp/client"
	"example.com/ogcp-pb/ogcp"
)

// Handlers 实现 Telemetry 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service

	// ClientID 与 Connectors 由业务注入，用于构造快照报文。
	ClientID   string
	Connectors int
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

// Init 给周期任务的业务形态字段填默认值，业务可按需覆盖。
func (h *Handlers) Init() {
	if h.Connectors <= 0 {
		h.Connectors = 2
	}
}

// 编译期断言：本组周期任务必须由本类型实现。
var _ client.TelemetryTasks = (*Handlers)(nil)

// BuildConnectorSnapshotReq 构造本轮要发送的连接器快照（单向）。
func (h *Handlers) BuildConnectorSnapshotReq(ctx context.Context) (*ogcp.ConnectorSnapshotReq, error) {
	if h.ClientID == "" || h.Connectors <= 0 {
		return nil, nil
	}
	conns := make([]*ogcp.StatusNotificationReq, 0, h.Connectors)
	for i := 1; i <= h.Connectors; i++ {
		conns = append(conns, &ogcp.StatusNotificationReq{
			ConnectorId: uint32(i),
			Status:      ogcp.ConnectorStatus_CONNECTOR_IDLE,
			ErrorCode:   "NoError",
		})
	}
	return &ogcp.ConnectorSnapshotReq{
		ChargePointId:  h.ClientID,
		State:          ogcp.ConnectionState_CONN_AVAILABLE,
		ConnectorCount: uint32(h.Connectors),
		Connectors:     conns,
		SnapshotAt:     &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}
