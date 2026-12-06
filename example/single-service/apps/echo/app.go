// Package echo 是单服务示例：登录与回显。
package echo

import (
	"context"

	echopb "example.com/single-service/apps/echo/proto"
	"example.com/single-service/internal/p"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Service 承载 echo 业务逻辑。
type Service struct {
	Out echopb.ServerService
}

// New 构造业务实例并注册入站处理。
func New(out echopb.ServerService) *Service {
	s := &Service{Out: out}
	out.RegisterSessionHandler(s)
	out.RegisterTelemetryHandler(s)
	return s
}

// Handlers 返回入站处理表。
func (s *Service) Handlers() map[uint32]interaction.Handler { return s.Out.Handlers() }

// OnStart 运行时启动前回调。
func (s *Service) OnStart(ctx context.Context) error { return nil }

// OnStop 运行时停止后回调。
func (s *Service) OnStop(ctx context.Context) error { return nil }

// LoginReq 客户端登录。
func (s *Service) LoginReq(c *interaction.Context, req *echopb.LoginReq) (*echopb.LoginAns, error) {
	if p.Log != nil {
		p.Log.Info("echo: 客户端登录", "client_id", req.GetClientId())
	}
	return &echopb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}

// EchoReq 回显请求内容。
func (s *Service) EchoReq(c *interaction.Context, req *echopb.EchoReq) (*echopb.EchoAns, error) {
	return &echopb.EchoAns{
		Payload: req.GetPayload(),
		Length:  uint32(len(req.GetPayload())),
	}, nil
}
