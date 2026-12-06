package p

import "context"

// 跨服业务接口总览：只声明真正需要跨服调用的能力。
// prism gen 检测到接口后，会在对应句柄上生成 API 字段，由 Go 编译器强校验实现。
// 需要生命周期钩子时，在同包内声明（可选，二选一）：
//
//	func initUser() error / var OnInit func() error
//	func closeUser() error / var OnClose func() error

// CeisAPI 是 ceis 暴露给其他服务的能力。
type CeisAPI interface {
	// SendToDevice 向指定设备下发指令。
	SendToDevice(ctx context.Context, deviceID, cmd string) error
	// LastStatus 返回设备最近一次上报。
	LastStatus(deviceID string) ([]byte, bool)
	// ReportCount 返回设备累计上报次数。
	ReportCount(deviceID string) int64
}

// MonitorAPI 是 monitor 暴露给其他服务的能力。
type MonitorAPI interface {
	// RecordEvent 记录一次事件。
	RecordEvent(src string)
	// EventCount 返回事件计数。
	EventCount(src string) int64
}
