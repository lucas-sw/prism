// Package ogcpbackup 是主云连接服务的装配壳。
package ogcp

import (
	"context"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/apps/ogcp_backup/controller"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 ogcp_backup 的运行时装配产物。
type Service struct {
	Out        ogcppb.ClientService
	Controller *controller.Controller
}

// New 组装协议出入站。
func New(out ogcppb.ClientService) *Service {
	return &Service{Out: out, Controller: controller.New(out, "ogcp-backup-001")}
}

// Handlers 返回入站处理表（由 controller 注册）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 拨号完成后启动登录循环。
func (s *Service) OnStart(ctx context.Context) error { return s.Controller.Start(ctx) }

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
