// Package session 是 session 组的业务实现。
package session

import (
	"context"
	"log/slog"

	client "example.com/ceis-client/gen/ceis/client"
	"example.com/ceis-pb/ceis"
)

// Handlers 实现 Session 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service

	// ClientID 由生成的 main 注入（来自 [service] client_id 或 -device）。
	ClientID string
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

// 编译期断言：本组周期任务必须由本类型实现。
var _ client.SessionTasks = (*Handlers)(nil)

// Init 周期任务的业务形态初始化，由生成的 main 在注册后调用。
func (h *Handlers) Init() {}

// BuildHeartbeatReqDcps 构造本轮要发送的 HeartbeatReqDcps；返回 nil 表示本轮跳过。
func (h *Handlers) BuildHeartbeatReqDcps(ctx context.Context) (*ceis.HeartbeatReqDcps, error) {
	if h.ClientID == "" {
		return nil, nil
	}
	return &ceis.HeartbeatReqDcps{}, nil
}

// OnHeartbeatAnsDcps 在收到应答或失败后回调。
func (h *Handlers) OnHeartbeatAnsDcps(ctx context.Context, ans *ceis.HeartbeatAnsDcps, err error) {
}
