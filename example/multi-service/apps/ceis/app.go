// Package ceis 是设备接入服务的装配壳：负责生命周期与跨服契约实现。
//
// 业务实现位于 service/<group>/；分组装配见 app_gen.go；对外契约见 api/。
package ceis

import (
	"context"

	ceisapi "example.com/multi-service/apps/ceis/api"
	ceispb "example.com/multi-service/apps/ceis/proto"
	"example.com/multi-service/internal/gen/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// 编译期断言：本服务实现跨服契约。
var _ ceisapi.API = (*Service)(nil)

// Service 是服务 ceis 的运行时实例。
type Service struct {
	out      ceispb.ServerService
	api      API
	handlers map[uint32]interaction.Handler
}

// New 组装全部分组；out 是协议出入站句柄。
//
// 分组装配由 app_gen.go 的 build() 完成，本函数只持有结果。
func New(out ceispb.ServerService) *Service {
	api, handlers, _ := build()
	return &Service{out: out, api: api, handlers: handlers}
}

// Handlers 返回入站处理表（各分组控制器的转发入口）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.handlers }

// SendToDevice 向指定设备下发指令（跨服契约实现）。
func (s *Service) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	return s.api.GroupRemoteCmd().SendToDevice(ctx, deviceID, cmd)
}

// LastReport 返回设备最近一次上报（跨服契约实现）。
func (s *Service) LastReport(deviceID string) ([]byte, bool) {
	return s.api.GroupTelemetry().LastReport(deviceID)
}

// ReportCount 返回设备累计上报次数（跨服契约实现）。
func (s *Service) ReportCount(deviceID string) int64 {
	return s.api.GroupTelemetry().ReportCount(deviceID)
}

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error {
	if p.Log != nil {
		p.Log.Info("ceis 启动")
	}
	return nil
}

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error {
	if p.Log != nil {
		p.Log.Info("ceis 停止")
	}
	return nil
}
