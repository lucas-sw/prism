package interaction

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// Sender 是「指向某条连接」的出站能力。
//
// 放在交互层而不是装配层，是为了让生成的业务代码可以直接引用它，
// 而不必 import assembly——接口形状与装配层的实现保持一致即可。
type Sender interface {
	// Send 发一条单向报文。
	Send(ctx context.Context, cmd uint32, req proto.Message) error
	// Call 发一条请求并等待应答写入 resp。
	Call(ctx context.Context, cmd uint32, req, resp proto.Message) error
}

// Router 是服务端按设备定位的出站能力。
//
// 客户端只有一条连接，用 Sender 就够；服务端面对 N 台设备，
// 必须显式选择目标，因此单独一个形状。
type Router interface {
	// To 返回指向指定设备的发送器；设备离线时调用返回错误。
	To(clientID string) Sender
	// Broadcast 返回向全部在线设备广播的发送器。
	Broadcast() Sender
}
