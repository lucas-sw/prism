// Package order 是 order 组的业务实现。
package order

import (

	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 Order 组接口。
type Handlers struct {
}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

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
