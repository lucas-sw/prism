// Package telemetry 是 telemetry 组的业务实现。
package telemetry

import (

	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 Telemetry 组接口。
type Handlers struct {
}

// New 构造业务实现。
func New() *Handlers { return &Handlers{} }

func (h *Handlers) DcpspTermStateV3Req(ctx *interaction.Context, req *ceis.DcpspTermStateV3Req) error {
	return nil
}

func (h *Handlers) DcpspAppsReq(ctx *interaction.Context, req *ceis.DcpspAppsReq) (*ceis.DcpspAppsAns, error) {
	return &ceis.DcpspAppsAns{}, nil
}

func (h *Handlers) DcpspADModuleReq(ctx *interaction.Context, req *ceis.DcpspADModuleReq) error {
	return nil
}

func (h *Handlers) DcpspOcpsChargingOrderV2Req(ctx *interaction.Context, req *ceis.DcpspOcpsChargingOrderV2Req) error {
	return nil
}
