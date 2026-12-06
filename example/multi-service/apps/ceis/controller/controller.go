// Package controller 是 ceis 的协议入站层：按业务拆分文件（login/report/api）。
package controller

import (
	ceispb "example.com/multi-service/apps/ceis/proto"
	"example.com/multi-service/apps/ceis/service/telemetry"
)

// Controller 承载 ceis 的入站命令处理。
type Controller struct {
	Out    ceispb.ServerService
	Engine *telemetry.Engine
}

// New 构造控制器并注册入站处理。
func New(out ceispb.ServerService, engine *telemetry.Engine) *Controller {
	c := &Controller{Out: out, Engine: engine}
	out.RegisterSessionHandler(c)
	out.RegisterTelemetryHandler(c)
	return c
}
