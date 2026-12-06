// Package handler 是 CEIS 客户端（DCPS 侧）的业务实现。
package handler

import (
	"log/slog"

	"example.com/ceis-client/internal/pb/ceis"
	"example.com/prism/pkg/interaction"
)

// Handlers 处理服务端下发的远控命令。
type Handlers struct {
	Log *slog.Logger
}

// New 构造业务实现。
func New(log *slog.Logger) *Handlers { return &Handlers{Log: log} }

func (h *Handlers) RcmdDcpsConfigReq(_ *interaction.Context, req *ceis.RcmdDcpsConfigReq) (*ceis.RcmdDcpsConfigAns, error) {
	h.Log.Info("业务: 收到配置下发", "msg_id", req.MsgId, "hb_interval", req.HbInterval, "debug", req.IsDebug)
	return &ceis.RcmdDcpsConfigAns{MsgId: req.MsgId, Result: ceis.ResultEnum_successRes}, nil
}

func (h *Handlers) RcmdCallPowerLimitReq(_ *interaction.Context, req *ceis.RcmdCallPowerLimitReq) (*ceis.RcmdCallPowerLimitAns, error) {
	h.Log.Info("业务: 收到功率限制", "msg_id", req.MsgId, "pile_limit", req.PileLimitPower)
	return &ceis.RcmdCallPowerLimitAns{MsgId: req.MsgId, Result: ceis.ResultEnum_successRes}, nil
}

func (h *Handlers) RcmdOrderRateQueryReq(_ *interaction.Context, req *ceis.RcmdOrderRateQueryReq) (*ceis.RcmdOrderRateQueryAns, error) {
	h.Log.Info("业务: 收到费率查询", "msg_id", req.MsgId)
	return &ceis.RcmdOrderRateQueryAns{MsgId: req.MsgId, Result: ceis.ResultEnum_successRes}, nil
}

func (h *Handlers) RcmdFaultInputReq(_ *interaction.Context, req *ceis.RcmdFaultInputReq) (*ceis.RcmdFaultInputAns, error) {
	h.Log.Info("业务: 收到故障录入", "msg_id", req.MsgId, "type", req.FaultType.String(), "guns", len(req.GunFault))
	return &ceis.RcmdFaultInputAns{MsgId: req.MsgId, Result: ceis.ResultEnum_successRes}, nil
}
