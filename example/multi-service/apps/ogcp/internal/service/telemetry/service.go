// Package telemetry 是 telemetry 分组的业务实现（用户所有）。
// 生成器只在首次创建本文件，之后不会覆盖；请在此实现业务逻辑。
package telemetry

// Service 是 telemetry 分组的业务实现。
type Service struct{}

// New 构造业务实例。
func New() *Service { return &Service{} }
