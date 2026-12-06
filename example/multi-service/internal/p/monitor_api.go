package p

// MonitorAPI 是 monitor 服务暴露给其他服务的业务方法集合。
type MonitorAPI interface {
	// RecordEvent 记录一次来自 src 的事件。
	RecordEvent(src string)
	// EventCount 返回 src 的事件计数。
	EventCount(src string) int64
}
