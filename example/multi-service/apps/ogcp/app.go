// Package ogcp 是主云连接服务（client 端）的装配壳。
package ogcp

import (
	"context"

	ogcppb "example.com/multi-service/apps/ogcp/proto"
	"example.com/multi-service/internal/gen/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 ogcp 的运行时实例。
type Service struct {
	handlers map[uint32]interaction.Handler
}

// New 组装全部分组；out 是协议出入站句柄，出站调用通过 p.SvcOgcp 暴露。
func New(out ogcppb.ClientService) *Service {
	_, handlers, _ := build()
	return &Service{handlers: handlers}
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.handlers }

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error {
	if p.Log != nil {
		p.Log.Info("ogcp 启动")
	}
	return nil
}

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
