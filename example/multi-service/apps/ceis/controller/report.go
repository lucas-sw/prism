package controller

import (
	"example.com/multi-service/internal/common"
	"example.com/multi-service/internal/gen/p"

	ceispb "example.com/multi-service/apps/ceis/proto"
	ceisutils "example.com/multi-service/apps/ceis/utils"
	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// ReportReq 设备上报：落缓存 → 转发云端 → 返回结果。
func (c *Controller) ReportReq(ctx *interaction.Context, req *ceispb.ReportReq) (*ceispb.ReportAns, error) {
	dev := common.FirstNonEmpty(req.GetClientId(), ctx.ClientID)
	c.Engine.Record(dev, ceisutils.ReportKey(dev), req.GetPayload())

	forwarded := "none"
	if p.SvcOgcp != nil {
		_, err := p.SvcOgcp.Out.Telemetry().ForwardReq(ctx.Ctx(), &ogcppb.ForwardReq{
			ClientId: dev, DeviceId: dev, Payload: req.GetPayload(),
		})
		if err == nil {
			forwarded = "ogcp"
		} else {
			forwarded = "failed"
		}
	}
	return &ceispb.ReportAns{Ok: true, Forwarded: forwarded}, nil
}

// NotifyReq 单向遥测：只落缓存与计数，不回应答。
func (c *Controller) NotifyReq(ctx *interaction.Context, req *ceispb.NotifyReq) error {
	dev := common.FirstNonEmpty(req.GetClientId(), ctx.ClientID)
	c.Engine.Record(dev, ceisutils.NotifyKey(dev), req.GetPayload())
	return nil
}
