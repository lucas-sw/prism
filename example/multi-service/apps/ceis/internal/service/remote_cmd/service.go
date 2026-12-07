// Package remote_cmd 是 remote_cmd 分组的业务实现（用户所有）。
// 生成器只在首次创建本文件，之后不会覆盖；请在此实现业务逻辑。
package remote_cmd

import (
	"context"
	"fmt"

	pb "example.com/multi-service/internal/pb/ceis"
	"example.com/multi-service/apps/ceis/internal/gen/p"
)

// Service 是 remote_cmd 分组的业务实现。
type Service struct{}

// New 构造业务实例。
func New() *Service { return &Service{} }

// SendToDevice 向指定设备下发指令（供跨服契约使用）。
//
// 通过本服务的出站句柄定位连接：To(clientID) 离线时调用会返回错误。
func (s *Service) SendToDevice(ctx context.Context, deviceID, cmd string) error {
	if deviceID == "" {
		return fmt.Errorf("ceis: empty device id")
	}
	if p.SvcCeis == nil {
		return fmt.Errorf("ceis: 服务未就绪")
	}
	_, err := p.SvcCeis.Out.To(deviceID).RemoteCmd().CommandReq(ctx, &pb.CommandReq{
		RequestId: 1, DeviceId: deviceID, Cmd: cmd,
	})
	if err != nil {
		return fmt.Errorf("ceis: send to %s: %w", deviceID, err)
	}
	return nil
}
