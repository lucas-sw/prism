// Package session 是大棚节点的会话周期任务：注册身份、心跳。
package session

import (
	"context"
	"log/slog"
	"time"

	client "example.com/agri-client/gen/agri/client"
	"example.com/agri-pb/agri"
)

// Handlers 实现 Session 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service

	// ClientID 由生成的 main 注入（来自 [service] client_id 或 -device）。
	ClientID string

	startedAt time.Time
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers {
	return &Handlers{Log: log, Svc: svc, startedAt: time.Now()}
}

// Init 周期任务初始化：本组只需记录启动时间。
func (h *Handlers) Init() { h.startedAt = time.Now() }

// BuildHeartbeatReq 构造本轮心跳；身份未就绪时跳过。
func (h *Handlers) BuildHeartbeatReq(ctx context.Context) (*agri.HeartbeatReq, error) {
	if h.ClientID == "" {
		return nil, nil
	}
	return &agri.HeartbeatReq{
		NodeId:  h.ClientID,
		UptimeS: uint32(time.Since(h.startedAt).Seconds()),
	}, nil
}

// OnHeartbeatAns 心跳回执：记录云端时间。
func (h *Handlers) OnHeartbeatAns(ctx context.Context, ans *agri.HeartbeatAns, err error) {
	if err != nil {
		h.Log.Warn("心跳失败", "err", err)
		return
	}
	h.Log.Debug("心跳正常", "server_time", ans.GetServerTime().GetMillis())
}
