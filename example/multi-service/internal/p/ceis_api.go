package p

import "context"

// CeisAPI 是 ceis 服务暴露给其他服务的业务方法集合。
type CeisAPI interface {
	// SendToDevice 向指定设备下发指令（走 CEIS 到设备的连接）。
	SendToDevice(ctx context.Context, deviceID, cmd string) error
	// LastStatus 返回设备最近一次上报内容。
	LastStatus(deviceID string) ([]byte, bool)
}
