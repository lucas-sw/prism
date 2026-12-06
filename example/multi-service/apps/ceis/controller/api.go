package controller

import (
	"context"
	"fmt"

	ceisapi "example.com/multi-service/apps/ceis/api"
	ceispb "example.com/multi-service/apps/ceis/proto"
)

// 编译期断言：controller 实现跨服契约。
var _ ceisapi.API = (*Controller)(nil)

// SendToDevice 向设备下发指令（供其他服务调用）。
func (c *Controller) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	if deviceID == "" {
		return fmt.Errorf("ceis: empty device id")
	}
	if _, err := c.Out.To(deviceID).RemoteCmd().CommandReq(ctx, &ceispb.CommandReq{
		RequestId: 1, DeviceId: deviceID, Cmd: cmd,
	}); err != nil {
		return fmt.Errorf("ceis: send to %s: %w", deviceID, err)
	}
	c.Engine.MarkCmd(deviceID, cmd)
	return nil
}

// LastReport 返回设备最近上报（供其他服务调用）。
func (c *Controller) LastReport(deviceID string) ([]byte, bool) { return c.Engine.Last(deviceID) }

// ReportCount 返回设备上报次数（供其他服务调用）。
func (c *Controller) ReportCount(deviceID string) int64 { return c.Engine.Count(deviceID) }
