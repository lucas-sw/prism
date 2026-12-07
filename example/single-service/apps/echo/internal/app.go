// Package echo 是服务 echo 的装配壳：负责生命周期，分组装配由 app_gen.go 完成。
//
// 业务实现写在 service/<group>/；跨服契约写在 api/ 并由本文件实现。
package echo

import (
	"context"

	echopb "example.com/single-service/internal/pb/echo"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 是服务 echo 的运行时实例。
type Service struct {
	out      echopb.ServerService
	api      API
	handlers map[uint32]interaction.Handler
}

// New 组装全部分组；out 是协议出入站句柄。
func New(out echopb.ServerService) (*Service, error) {
	api, handlers, err := Build()
	if err != nil {
		return nil, err
	}
	return &Service{out: out, api: api, handlers: handlers}, nil
}

// Handlers 返回入站处理表（各分组控制器的转发入口）。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.handlers }

// OnStart 在运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 在运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }
