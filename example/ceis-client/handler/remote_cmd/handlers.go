// Package remote_cmd 是 CEIS 终端响应云端下发。
package remote_cmd

import (
	appp "example.com/ceis-client/p"
	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 RemoteCmdHandler。
type Handlers struct {
	limitPower uint32
}

// New 构造业务实现。
func New() *Handlers { return &Handlers{limitPower: 250} }

// LimitPower 返回当前功率上限（供业务使用）。
func (h *Handlers) LimitPower() uint32 { return h.limitPower }

// RcmdDcpsConfigReq 云端下发配置。
func (h *Handlers) RcmdDcpsConfigReq(c *interaction.Context, req *ceis.RcmdDcpsConfigReq) (*ceis.RcmdDcpsConfigAns, error) {
	appp.Log.Info("业务: 收到配置下发", "msg_id", req.GetMsgId(), "debug", req.GetIsDebug())
	return &ceis.RcmdDcpsConfigAns{MsgId: req.GetMsgId()}, nil
}

// RcmdCallPowerLimitReq 云端限制功率。
func (h *Handlers) RcmdCallPowerLimitReq(c *interaction.Context, req *ceis.RcmdCallPowerLimitReq) (*ceis.RcmdCallPowerLimitAns, error) {
	if p := req.GetPileLimitPower(); p > 0 {
		h.limitPower = p
	}
	appp.Log.Info("业务: 功率上限调整", "limit_w", h.limitPower)
	return &ceis.RcmdCallPowerLimitAns{MsgId: req.GetMsgId()}, nil
}

// RcmdOrderRateQueryReq 云端查询费率。
func (h *Handlers) RcmdOrderRateQueryReq(c *interaction.Context, req *ceis.RcmdOrderRateQueryReq) (*ceis.RcmdOrderRateQueryAns, error) {
	appp.Log.Info("业务: 费率查询", "msg_id", req.GetMsgId())
	return &ceis.RcmdOrderRateQueryAns{MsgId: req.GetMsgId()}, nil
}

// RcmdFaultInputReq 云端注入故障。
func (h *Handlers) RcmdFaultInputReq(c *interaction.Context, req *ceis.RcmdFaultInputReq) (*ceis.RcmdFaultInputAns, error) {
	appp.Log.Info("业务: 故障注入", "msg_id", req.GetMsgId())
	return &ceis.RcmdFaultInputAns{MsgId: req.GetMsgId()}, nil
}
