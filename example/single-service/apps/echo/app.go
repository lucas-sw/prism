// Package echo 是服务 echo 的装配壳：只组装协议出入站与生命周期。
//
// 跨服契约 apps/echo/api.API 由 controller 实现（可委托给 service/ 引擎）。
package echo

import (
	"context"

	"example.com/single-service/apps/echo/controller"
	echopb "example.com/single-service/apps/echo/proto"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 echo 的运行时装配产物。
type Service struct {
	Out        echopb.ServerService
	Controller *controller.Controller
}

// New 组装协议出入站；复杂业务放 controller/、service/、utils/。
func New(out echopb.ServerService) *Service {
	return &Service{Out: out, Controller: controller.New(out)}
}

// Handlers 返回入站处理表（由 controller 注册）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
