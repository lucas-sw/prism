// Package remote_cmd 是 remote_cmd 组的业务实现。
package remote_cmd

import (
	"log/slog"

	client "example.com/ceis-client/gen/ceis/client"
	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 RemoteCmd 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc client.Service
}

// New 构造业务实现。
func New(log *slog.Logger, svc client.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

func (h *Handlers) RcmdDcpsConfigReq(ctx *interaction.Context, req *ceis.RcmdDcpsConfigReq) (*ceis.RcmdDcpsConfigAns, error) {
	return &ceis.RcmdDcpsConfigAns{}, nil
}

func (h *Handlers) RcmdCallPowerLimitReq(ctx *interaction.Context, req *ceis.RcmdCallPowerLimitReq) (*ceis.RcmdCallPowerLimitAns, error) {
	return &ceis.RcmdCallPowerLimitAns{}, nil
}

func (h *Handlers) RcmdOrderRateQueryReq(ctx *interaction.Context, req *ceis.RcmdOrderRateQueryReq) (*ceis.RcmdOrderRateQueryAns, error) {
	return &ceis.RcmdOrderRateQueryAns{}, nil
}

func (h *Handlers) RcmdFaultInputReq(ctx *interaction.Context, req *ceis.RcmdFaultInputReq) (*ceis.RcmdFaultInputAns, error) {
	return &ceis.RcmdFaultInputAns{}, nil
}
