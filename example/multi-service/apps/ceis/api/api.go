// Package api 是 ceis 的跨服契约：其他服务只依赖本包，不碰 ceis 业务实现。
package api

import "context"

// API 是 ceis 暴露给其他服务的业务能力。
type API interface {
	// SendToDevice 向指定设备下发指令。
	SendToDevice(ctx context.Context, deviceID, cmd string) error
	// LastReport 返回设备最近一次上报内容。
	LastReport(deviceID string) ([]byte, bool)
	// ReportCount 返回设备累计上报次数。
	ReportCount(deviceID string) int64
}
