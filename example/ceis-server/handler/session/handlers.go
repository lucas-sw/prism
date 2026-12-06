// Package session 是 session 组的业务实现。
package session

import (
	"log/slog"

	server "example.com/ceis-server/gen/ceis/server"
	"example.com/ceis-pb/ceis"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// Handlers 实现 Session 组接口。
type Handlers struct {
	Log *slog.Logger
	Svc server.Service
}

// New 构造业务实现。
func New(log *slog.Logger, svc server.Service) *Handlers { return &Handlers{Log: log, Svc: svc} }

func (h *Handlers) LoginReqDCPS(ctx *interaction.Context, req *ceis.LoginReqDCPS) (*ceis.LoginAnsDcps, error) {
	return &ceis.LoginAnsDcps{}, nil
}

func (h *Handlers) ConfigV3Req(ctx *interaction.Context, req *ceis.ConfigV3Req) (*ceis.ConfigAns, error) {
	return &ceis.ConfigAns{}, nil
}

func (h *Handlers) HeartbeatReqDcps(ctx *interaction.Context, req *ceis.HeartbeatReqDcps) (*ceis.HeartbeatAnsDcps, error) {
	return &ceis.HeartbeatAnsDcps{}, nil
}
