// Package order 是 order 组的业务实现。
package order

import (
	"log/slog"

	server "example.com/ceis-server/gen/ceis/server"
	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 Order 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

func (h *Handlers) DcpspOcpsStartOrderReq(ctx *interaction.Context, req *ceis.DcpspOcpsStartOrderReq) (*ceis.DcpspOcpsStartOrderAns, error) {
	return &ceis.DcpspOcpsStartOrderAns{}, nil
}

func (h *Handlers) DcpspOcpsStopOrderReq(ctx *interaction.Context, req *ceis.DcpspOcpsStopOrderReq) (*ceis.DcpspOcpsStopOrderAns, error) {
	return &ceis.DcpspOcpsStopOrderAns{}, nil
}

func (h *Handlers) DcpspOcpsOrderResultReq(ctx *interaction.Context, req *ceis.DcpspOcpsOrderResultReq) (*ceis.DcpspOcpsOrderResultAns, error) {
	return &ceis.DcpspOcpsOrderResultAns{}, nil
}

func (h *Handlers) DcpspOcpsStartSuccessReq(ctx *interaction.Context, req *ceis.DcpspOcpsStartSuccessReq) (*ceis.DcpspOcpsStartSuccessAns, error) {
	return &ceis.DcpspOcpsStartSuccessAns{}, nil
}
