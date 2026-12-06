package controller

import (
	"example.com/multi-service/internal/common"
	"example.com/multi-service/internal/gen/p"

	ceispb "example.com/multi-service/apps/ceis/proto"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// LoginReq 处理设备登录（client_id 由协议绑定）。
func (c *Controller) LoginReq(ctx *interaction.Context, req *ceispb.LoginReq) (*ceispb.LoginAns, error) {
	dev := common.FirstNonEmpty(req.GetClientId(), ctx.ClientID)
	if p.Log != nil {
		p.Log.Info("ceis: 设备登录", "device", dev)
	}
	return &ceispb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}
