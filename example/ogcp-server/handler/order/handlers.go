// Package order 是 OGCP 交易组业务：授权、开始/停止交易、结算。
package order

import (
	"fmt"
	"log/slog"
	"sync"
	"time"

	server "example.com/ogcp-server/gen/ogcp/server"
	"example.com/ogcp-pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Transaction 是一笔充电交易。
type Transaction struct {
	ID, Connector uint32
	CP            string
	IDTag         string
	MeterStart    uint32
	StartedAt     time.Time
}

// Handlers 实现 OrderHandler。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service

	mu    sync.Mutex
	txs   map[uint32]*Transaction
	txSeq uint32
	auth  uint32
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers {
	return &Handlers{Log: log, Svc: svc, txs: map[uint32]*Transaction{}}
}

func (h *Handlers) AuthorizeReq(c *interaction.Context, req *ogcp.AuthorizeReq) (*ogcp.AuthorizeAns, error) {
	h.mu.Lock()
	h.auth++
	ref := fmt.Sprintf("AUTH-%05d", h.auth)
	h.mu.Unlock()

	h.Log.Info("业务: 授权校验", "cp", c.ClientID, "idTag", req.IdTag, "connector", req.ConnectorId, "ref", ref)
	return &ogcp.AuthorizeAns{Result: ogcp.RequestResult_REQUEST_ACCEPTED, AuthRef: ref}, nil
}

func (h *Handlers) StartTransactionReq(c *interaction.Context, req *ogcp.StartTransactionReq) (*ogcp.StartTransactionAns, error) {
	h.mu.Lock()
	h.txSeq++
	tx := &Transaction{
		ID: h.txSeq, CP: c.ClientID, Connector: req.ConnectorId,
		IDTag: req.IdTag, MeterStart: req.MeterStartWh, StartedAt: time.Now(),
	}
	h.txs[tx.ID] = tx
	h.mu.Unlock()

	h.Log.Info("业务: 开始交易", "tx", tx.ID, "cp", c.ClientID,
		"connector", req.ConnectorId, "idTag", req.IdTag, "meterStart", req.MeterStartWh)
	return &ogcp.StartTransactionAns{TransactionId: tx.ID, Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}

func (h *Handlers) StopTransactionReq(c *interaction.Context, req *ogcp.StopTransactionReq) (*ogcp.StopTransactionAns, error) {
	h.mu.Lock()
	tx := h.txs[req.TransactionId]
	if tx == nil {
		h.mu.Unlock()
		h.Log.Warn("业务: 停止未知交易", "tx", req.TransactionId)
		return &ogcp.StopTransactionAns{Result: ogcp.RequestResult_REQUEST_REJECTED}, nil
	}
	used := req.MeterStopWh - tx.MeterStart
	dur := time.Since(tx.StartedAt)
	h.mu.Unlock()

	h.Log.Info("业务: 结束交易", "tx", tx.ID, "cp", tx.CP, "connector", tx.Connector,
		"meterStop", req.MeterStopWh, "usedWh", used,
		"duration", dur.Round(time.Second).String(), "reason", req.Reason.String())
	return &ogcp.StopTransactionAns{Result: ogcp.RequestResult_REQUEST_ACCEPTED}, nil
}

func (h *Handlers) TransactionSettledReq(c *interaction.Context, req *ogcp.TransactionSettledReq) error {
	h.Log.Info("业务: 交易结算", "cp", c.ClientID, "tx", req.TransactionId,
		"total", fmt.Sprintf("%.3fkWh", float64(req.TotalWh)/1000),
		"cost", fmt.Sprintf("%.2f", float64(req.TotalCost)/100),
		"duration", time.Duration(req.DurationS)*time.Second)
	return nil
}
