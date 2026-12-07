// Package session 是 ceis 的会话分组业务实现。
package session

import (
	"context"

	pb "example.com/multi-service/internal/pb/ceis"
	"example.com/multi-service/apps/ceis/internal/gen/p"
)

// Service 是 session 分组的业务实现。
type Service struct{}

// New 构造业务实例。
func New() *Service { return &Service{} }

// LoginReq 处理设备登录：client_id 由协议 bind_field 绑定为连接身份。
func (s *Service) LoginReq(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
	clientId := req.GetClientId()
	if p.Log != nil {
		p.Log.Info("ceis: 设备登录", "device", clientId)
	}
	return &pb.LoginAns{Ok: true, HeartbeatS: 5}, nil
}
