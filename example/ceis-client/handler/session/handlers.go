// Package session 是 CEIS 终端会话：周期心跳与登录。
package session

import (
	"context"
	"time"

	appp "example.com/ceis-client/p"
	"example.com/ceis-pb/ceis"
)

// Handlers 实现 SessionTasks。
type Handlers struct {
	// ClientID 由生成的 main 注入（来自 [service] client_id 或 -device）。
	ClientID string
}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

// Init 周期任务初始化。
func (h *Handlers) Init() {}

// BuildHeartbeatReqDcps 构造本轮心跳；身份未就绪时跳过。
func (h *Handlers) BuildHeartbeatReqDcps(ctx context.Context) (*ceis.HeartbeatReqDcps, error) {
	if h.ClientID == "" {
		return nil, nil
	}
	return &ceis.HeartbeatReqDcps{
		EmsState:    ceis.NetworkSateEnum_NET_STATE_ONLINE,
		CurrentTime: &ceis.DateTime{Millis: uint64(time.Now().UnixMilli())},
	}, nil
}

// OnHeartbeatAnsDcps 心跳回执。
func (h *Handlers) OnHeartbeatAnsDcps(ctx context.Context, ans *ceis.HeartbeatAnsDcps, err error) {
	if err != nil {
		appp.Log.Warn("心跳失败", "err", err)
	}
}
