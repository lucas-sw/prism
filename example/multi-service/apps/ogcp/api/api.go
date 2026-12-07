// Package api 是 ogcp 的跨服契约：其他服务只依赖本包，不碰 ogcp 业务实现。
package api

import "context"

// API 是 ogcp 暴露给其他服务的业务能力。
type API interface {
	// ForwardTelemetry 把设备上报转发到云端，返回是否成功。
	ForwardTelemetry(ctx context.Context, deviceID, payload string) (bool, error)
}
