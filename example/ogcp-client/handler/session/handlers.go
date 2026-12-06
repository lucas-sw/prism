// Package session 是 session 组的业务实现。
package session

import (
	"context"
	"log/slog"

	client "example.com/ogcp-client/gen/ogcp/client"
	"example.com/ogcp-pb/ogcp"
)

// Handlers 实现 Session 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service

	// ClientID 是本设备身份，注入后用于填充心跳报文。
	ClientID string
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

// Init 周期任务的业务形态初始化；本组无额外字段，保留以对齐生成调用。
func (h *Handlers) Init() {}

// 编译期断言：本组周期任务必须由本类型实现。
var _ client.SessionTasks = (*Handlers)(nil)

// BuildHeartbeatReq 构造本轮要发送的 HeartbeatReq。
// 返回 nil 表示本轮跳过；周期与调度由框架负责。
func (h *Handlers) BuildHeartbeatReq(ctx context.Context) (*ogcp.HeartbeatReq, error) {
	if h.ClientID == "" {
		return nil, nil // 身份未就绪，跳过本轮
	}
	return &ogcp.HeartbeatReq{ChargePointId: h.ClientID}, nil
}

// OnHeartbeatAns 在收到应答或失败后回调。
func (h *Handlers) OnHeartbeatAns(ctx context.Context, ans *ogcp.HeartbeatAns, err error) {
	if err != nil {
		h.Log.Warn("心跳失败", "err", err)
	}
}
