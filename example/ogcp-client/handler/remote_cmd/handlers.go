// Package remote_cmd 是 OGCP 远控组业务：CSMS 下发启动/停止/调档/复位。
package remote_cmd

import (
	"log/slog"
	"sync"
	"sync/atomic"

	client "example.com/ogcp-client/gen/ogcp/client"
	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 RemoteCmdHandler。
type Handlers struct {
	Log *slog.Logger

	mu     sync.Mutex
	limitA uint32
	txSeq  atomic.Uint32
}

// New 构造业务实现。svc 用于业务主动下发（本例中未使用，保留以对齐框架签名）。
func New(log *slog.Logger, _ client.Service) *Handlers { return &Handlers{Log: log, limitA: 32} }

// LimitA 返回当前限流值（供模拟器使用）。
func (h *Handlers) LimitA() uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.limitA
}

func (h *Handlers) RemoteStartTransactionReq(c *interaction.Context, req *ogcp.RemoteStartTransactionReq) (*ogcp.RemoteStartTransactionAns, error) {
	h.mu.Lock()
	if p := req.GetProfile(); p != nil && p.GetLimitAmps() > 0 {
		h.limitA = p.GetLimitAmps()
	}
	limit := h.limitA
	h.mu.Unlock()

	tx := h.txSeq.Add(1)
	h.Log.Info("业务: 收到远程启动", "requestId", req.RequestId,
		"connector", req.ConnectorId, "idTag", req.IdTag, "limitA", limit, "tx", tx)
	return &ogcp.RemoteStartTransactionAns{
		RequestId: req.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED, TransactionId: tx,
	}, nil
}

func (h *Handlers) RemoteStopTransactionReq(c *interaction.Context, req *ogcp.RemoteStopTransactionReq) (*ogcp.RemoteStopTransactionAns, error) {
	h.Log.Info("业务: 收到远程停止", "requestId", req.RequestId, "tx", req.TransactionId)
	return &ogcp.RemoteStopTransactionAns{RequestId: req.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}

func (h *Handlers) SetChargingProfileReq(c *interaction.Context, req *ogcp.SetChargingProfileReq) (*ogcp.SetChargingProfileAns, error) {
	p := req.GetProfile()
	if p == nil {
		return &ogcp.SetChargingProfileAns{RequestId: req.RequestId, Result: ogcp.RequestResult_REQUEST_REJECTED}, nil
	}
	h.mu.Lock()
	h.limitA = p.GetLimitAmps()
	h.mu.Unlock()

	h.Log.Info("业务: 应用充电档案", "requestId", req.RequestId, "connector", req.ConnectorId,
		"profileId", p.ProfileId, "stack", p.StackLevel, "limitA", p.LimitAmps)
	return &ogcp.SetChargingProfileAns{RequestId: req.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}

func (h *Handlers) ResetReq(c *interaction.Context, req *ogcp.ResetReq) (*ogcp.ResetAns, error) {
	kind := "soft"
	if req.Hard {
		kind = "hard"
	}
	h.Log.Info("业务: 收到复位", "requestId", req.RequestId, "type", kind)
	return &ogcp.ResetAns{RequestId: req.RequestId, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}
