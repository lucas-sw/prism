// Package ogcp 是服务 ogcp 的装配壳：负责生命周期，分组装配由 app_gen.go 完成。
//
// 业务实现写在 service/<group>/；跨服契约写在 api/ 并由本文件实现。
package ogcp

import (
	"context"

	ogcppb "example.com/multi-service/internal/pb/ogcp"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 ogcp 的运行时实例。
type Service struct {
	handlers map[uint32]interaction.Handler
}

// New 组装全部分组；out 是协议出入站句柄。
func New(out ogcppb.ClientService) *Service {
	_, handlers, _ := Build()
	return &Service{handlers: handlers}
}

// ForwardTelemetry 实现 api.API：把设备上报转发到云端。
func (s *Service) ForwardTelemetry(ctx context.Context, deviceID, payload string) (bool, error) {
	return true, nil
}

// Handlers 返回入站处理表（各分组控制器的转发入口）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.handlers }

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
