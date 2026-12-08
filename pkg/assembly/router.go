package assembly

import (
	"context"

	"github.com/lucas-sw/prism/pkg/interaction"
	"google.golang.org/protobuf/proto"
)

// Router 是服务端按设备定位的出站能力。
//
// 客户端只有一条连接，用 Sender 就够；服务端面对 N 台设备，
// 必须显式选择目标，所以单独一个形状，避免把「发给谁」藏进隐式状态。
type Router = interaction.Router

// Router 返回服务端出站路由器。
//
// 仅服务端有意义：客户端请用 Sender()。
func (r *Runtime) Router() Router { return router{rt: r} }

type router struct{ rt *Runtime }

// To 实现 Router。
func (rt router) To(clientID string) Sender { return peerSender{rt: rt.rt, clientID: clientID} }

// Broadcast 实现 Router。
func (rt router) Broadcast() Sender { return broadcastSender{rt: rt.rt} }

// peerSender 把发送定向到一台设备。
type peerSender struct {
	rt       *Runtime
	clientID string
}

// Send 实现 Sender。
func (p peerSender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	return p.rt.eg.Send(ctx, p.rt.PeerConn(p.clientID), cmd, req)
}

// Call 实现 Sender。
func (p peerSender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	return p.rt.eg.Call(ctx, p.rt.PeerConn(p.clientID), cmd, req, resp)
}

// broadcastSender 向全部在线设备发送；单台失败不影响其它设备。
type broadcastSender struct{ rt *Runtime }

// Send 实现 Sender。
func (b broadcastSender) Send(ctx context.Context, cmd uint32, req proto.Message) error {
	var firstErr error
	for _, peer := range b.rt.Peers() {
		if err := b.rt.eg.Send(ctx, peer, cmd, req); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// Call 实现 Sender：广播不等待应答，语义上等同 Send。
func (b broadcastSender) Call(ctx context.Context, cmd uint32, req, resp proto.Message) error {
	var firstErr error
	for _, peer := range b.rt.Peers() {
		if err := b.rt.eg.Call(ctx, peer, cmd, req, resp); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}
