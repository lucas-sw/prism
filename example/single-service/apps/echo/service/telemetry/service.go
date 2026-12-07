// Package telemetry 是 telemetry 分组的业务实现（用户所有）。
// 生成器只在首次创建本文件，之后不会覆盖；请在此实现业务逻辑。
package telemetry

import (
	"context"
	"errors"
	"fmt"

	pb "example.com/single-service/apps/echo/proto"
)

// ErrNotImplemented 表示业务尚未实现。
// 生成的空实现统一返回该错误，避免「看起来成功其实没做」。
var ErrNotImplemented = errors.New("service: not implemented")

// Service 是 telemetry 分组的业务实现。
type Service struct{}

// New 构造业务实例。
func New() *Service { return &Service{} }

// EchoReq TODO: 实现业务。
func (s *Service) EchoReq(ctx context.Context, clientId string, payload string) (*pb.EchoAns, error) {
	return nil, fmt.Errorf("EchoReq: %w", ErrNotImplemented)
}
