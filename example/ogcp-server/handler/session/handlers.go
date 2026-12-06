// Package session 是 OGCP 会话组业务：注册、心跳、状态上报。
package session

import (
	"log/slog"
	"sync"
	"time"

	server "example.com/ogcp-server/gen/ogcp/server"
	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 SessionHandler。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service

	mu  sync.Mutex
	cps map[string]*cpInfo
}

type cpInfo struct {
	Vendor, Model, Firmware string
	Online                  bool
	LastSeen                time.Time
	Connectors              map[uint32]ogcp.ConnectorStatus
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers {
	return &Handlers{Log: log, Svc: svc, cps: map[string]*cpInfo{}}
}

func (h *Handlers) BootNotificationReq(c *interaction.Context, req *ogcp.BootNotificationReq) (*ogcp.BootNotificationAns, error) {
	h.mu.Lock()
	info := h.cps[req.ChargePointId]
	if info == nil {
		info = &cpInfo{Connectors: map[uint32]ogcp.ConnectorStatus{}}
		h.cps[req.ChargePointId] = info
	}
	info.Vendor, info.Model, info.Firmware = req.ChargePointVendor, req.ChargePointModel, req.FirmwareVersion
	info.Online, info.LastSeen = true, time.Now()
	online := 0
	for _, x := range h.cps {
		if x.Online {
			online++
		}
	}
	h.mu.Unlock()

	h.Log.Info("业务: 充电点接入",
		"cp", req.ChargePointId, "vendor", req.ChargePointVendor,
		"model", req.ChargePointModel, "fw", req.FirmwareVersion, "online", online)
	return &ogcp.BootNotificationAns{
		State:              ogcp.ConnectionState_CONN_AVAILABLE,
		HeartbeatIntervalS: 3,
		ServerTime:         &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}

func (h *Handlers) HeartbeatReq(c *interaction.Context, req *ogcp.HeartbeatReq) (*ogcp.HeartbeatAns, error) {
	h.mu.Lock()
	if info := h.cps[req.ChargePointId]; info != nil {
		info.LastSeen = time.Now()
	}
	h.mu.Unlock()
	return &ogcp.HeartbeatAns{ServerTime: &ogcp.Timestamp{Millis: uint64(time.Now().UnixMilli())}}, nil
}

func (h *Handlers) StatusNotificationReq(c *interaction.Context, req *ogcp.StatusNotificationReq) error {
	h.mu.Lock()
	info := h.cps[c.ClientID]
	if info == nil {
		info = &cpInfo{Connectors: map[uint32]ogcp.ConnectorStatus{}}
		h.cps[c.ClientID] = info
	}
	info.Connectors[req.ConnectorId] = req.Status
	h.mu.Unlock()

	h.Log.Info("业务: 状态变更", "cp", c.ClientID,
		"connector", req.ConnectorId, "status", req.Status.String(), "error", req.ErrorCode)
	return nil
}
