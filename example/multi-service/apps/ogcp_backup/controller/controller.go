// Package controller 是 ogcp_backup 的协议入站层：登录循环 + 云端控制。
package controller

import (
	"context"
	"time"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/gen/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Controller 承载 ogcp_backup 的入站命令处理与登录循环。
type Controller struct {
	Out      ogcppb.ClientService
	ClientID string
}

// New 构造控制器并注册入站处理。
func New(out ogcppb.ClientService, clientID string) *Controller {
	c := &Controller{Out: out, ClientID: clientID}
	out.RegisterRemoteCmdHandler(c)
	return c
}

// Start 启动登录循环（拨号完成后由框架 OnStart 调用）。
func (c *Controller) Start(ctx context.Context) error {
	go c.login(ctx)
	return nil
}

// login 重试登录直到成功或退出。
func (c *Controller) login(ctx context.Context) {
	logger := p.Log // 快照，避免退出期读全局
	for {
		if _, err := c.Out.Session().LoginReq(ctx, &ogcppb.LoginReq{ClientId: c.ClientID}); err == nil {
			if logger != nil {
				logger.Info("ogcp_backup: 已登录备云", "client_id", c.ClientID)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// ControlReq 云端下发控制：经 ceis 跨服契约下发到设备。
func (c *Controller) ControlReq(ctx *interaction.Context, req *ogcppb.ControlReq) (*ogcppb.ControlAns, error) {
	ok := false
	if p.SvcCeis != nil && req.GetDeviceId() != "" {
		if err := p.SvcCeis.API.SendToDevice(ctx.Ctx(), req.GetDeviceId(), req.GetCmd()); err == nil {
			ok = true
		}
	}
	return &ogcppb.ControlAns{RequestId: req.GetRequestId(), Ok: ok}, nil
}
