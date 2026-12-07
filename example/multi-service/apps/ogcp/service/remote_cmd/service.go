// Package remote_cmd 是 remote_cmd 分组的业务实现（用户所有）。
// 生成器只在首次创建本文件，之后不会覆盖；请在此实现业务逻辑。
package remote_cmd

import (
	"context"
	"errors"
	"fmt"

	pb "example.com/multi-service/apps/ogcp/proto"
)

// ErrNotImplemented 表示业务尚未实现。
// 生成的空实现统一返回该错误，避免「看起来成功其实没做」。
var ErrNotImplemented = errors.New("service: not implemented")

// Service 是 remote_cmd 分组的业务实现。
type Service struct{}

// New 构造业务实例。
func New() *Service { return &Service{} }

// ControlReq TODO: 实现业务。
func (s *Service) ControlReq(ctx context.Context, requestId uint32, deviceId string, cmd string) (*pb.ControlAns, error) {
	return nil, fmt.Errorf("ControlReq: %w", ErrNotImplemented)
}
