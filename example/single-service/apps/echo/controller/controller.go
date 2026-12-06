// Package controller 是服务 echo 的协议入站层：登录 + 回显。
package controller

import (
	"example.com/single-service/internal/common"

	echopb "example.com/single-service/apps/echo/proto"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Controller 承载 echo 的入站命令处理。
type Controller struct {
	Out echopb.ServerService
}

// New 构造控制器并注册入站处理。
func New(out echopb.ServerService) *Controller {
	c := &Controller{Out: out}
	out.RegisterSessionHandler(c)
	out.RegisterTelemetryHandler(c)
	return c
}

// LoginReq 处理登录命令。
func (c *Controller) LoginReq(ctx *interaction.Context, req *echopb.LoginReq) (*echopb.LoginAns, error) {
	_ = common.AppName
	return &echopb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}

// EchoReq 回显请求内容。
func (c *Controller) EchoReq(ctx *interaction.Context, req *echopb.EchoReq) (*echopb.EchoAns, error) {
	return &echopb.EchoAns{Payload: req.GetPayload(), Length: uint32(len(req.GetPayload()))}, nil
}
