package p

import "context"

// 跨服业务接口总览：只声明真实需要的跨服方法。
// 声明后 prism gen 会在对应句柄生成 API 字段，由 Go 编译器强校验实现。

// GatewayAPI 是网关暴露给其他服务的能力。
type GatewayAPI interface {
	// SendToDevice 向指定设备下发指令。
	SendToDevice(ctx context.Context, deviceID, cmd string) error
	// LastReport 返回设备最近一次上报内容。
	LastReport(deviceID string) ([]byte, bool)
	// ReportCount 返回设备累计上报次数。
	ReportCount(deviceID string) int64
}

// MetricsAPI 是指标服务暴露给其他服务的能力。
type MetricsAPI interface {
	// RecordEvent 记录一次事件。
	RecordEvent(src string)
	// EventCount 返回事件计数。
	EventCount(src string) int64
}
