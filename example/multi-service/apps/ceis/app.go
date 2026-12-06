// Package ceis 是设备接入服务的装配壳：只组装引擎、控制器与生命周期。
//
// 跨服契约 apps/ceis/api.API 由 controller 实现（委托 service/telemetry 引擎）。
package ceis

import (
	"context"

	"example.com/multi-service/apps/ceis/controller"
	ceispb "example.com/multi-service/apps/ceis/proto"
	"example.com/multi-service/apps/ceis/service/telemetry"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 ceis 的运行时装配产物。
type Service struct {
	Out        ceispb.ServerService
	Controller *controller.Controller
}

// New 组装协议出入站与业务引擎。
func New(out ceispb.ServerService) *Service {
	engine := telemetry.New()
	return &Service{Out: out, Controller: controller.New(out, engine)}
}

// Handlers 返回入站处理表（由 controller 注册）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
