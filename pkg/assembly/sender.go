package assembly

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// Sender 是与本端连接绑定的出站发送器。
//
// 它把「用哪个连接、怎么编码、怎么关联应答」都收在框架里，业务模块只需要
// 关心命令号与消息：internal/ 下的自研模块因此不必持有 *assembly.Runtime，
// 也不会因为拿不到 Conn 而写出 nil 判断。
//
// 客户端用自身连接；服务端应改用 PeerConn + Egress（按设备定向），
// 这里的 Sender 面向「单连接」的客户端场景。
type Sender interface {
	// Send 发一条单向帧，不等应答。
	Send(ctx context.Context, cmd uint32, req proto.Message) error
	// Call 发一条请求并等待应答写入 resp。
	Call(ctx context.Context, cmd uint32, req, resp proto.Message) error
}

// Sender 返回绑定本端连接的发送器，进程内创建一次即可长期复用。
//
// 断线期间调用返回 session.ErrOffline，重连后自动指回新连接。
func (r *Runtime) Sender() Sender { return sender{rt: r} }

// sender 是 Sender 的默认实现。
type sender struct{ rt *Runtime }

// Send 实现 Sender。
func (s sender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	return s.rt.eg.Send(ctx, s.rt.ClientConn(), cmd, req)
}

// Call 实现 Sender。
func (s sender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	return s.rt.eg.Call(ctx, s.rt.ClientConn(), cmd, req, resp)
}
