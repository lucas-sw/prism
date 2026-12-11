package assembly

// 本文件是 Runtime 暴露给业务的 Conn / Sender / Router。

import (
	"context"

	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/pkg/wire"
	"google.golang.org/protobuf/proto"
)

type dynConn struct {
	r        *Runtime
	clientID string // 配置的静态身份，离线时兜底
}

// Conn 是出站连接的稳定视图，与 interaction.Conn 接口一致。
type Conn = interaction.Conn

var _ Conn = dynConn{}

// Call 把调用转发给当前活跃连接（关联号由该连接分配）。
func (d dynConn) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	p := d.r.currentPeer()
	if p == nil {
		return nil, session.ErrOffline
	}
	return p.Call(ctx, cmd, payload)
}

// Send 把单向帧转发给当前活跃连接。
func (d dynConn) Send(cmd uint32, payload []byte) error {
	p := d.r.currentPeer()
	if p == nil {
		return session.ErrOffline
	}
	return p.Send(cmd, payload)
}

// Codec 返回当前连接的线格式实例；离线时返回 nil。
//
// 供 L4 在密钥协商后更新连接级编解码状态（如设置 AES key）。
func (d dynConn) Codec() wire.Codec {
	if p := d.r.currentPeer(); p != nil {
		return p.Codec()
	}
	return nil
}

// ClientID 优先返回活跃连接的身份，离线时回退到配置值。
func (d dynConn) ClientID() string {
	if p := d.r.currentPeer(); p != nil {
		if id := p.ClientID(); id != "" {
			return id
		}
	}
	return d.clientID
}

// currentPeer 读取当前活跃连接，可能在返回后立即失效，调用方需容忍发送失败。
func (r *Runtime) currentPeer() *session.Peer {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.peer == nil {
		return nil
	}
	select {
	case <-r.peer.Done():
		return nil
	default:
	}
	return r.peer
}

// ClientConn 返回客户端的动态连接视图，进程内创建一次即可长期复用。
func (r *Runtime) ClientConn() Conn { return dynConn{r: r, clientID: r.cfg.Service.ClientID} }

// PeerConn 返回服务端到指定设备的动态连接视图；设备离线时返回 ErrOffline。
func (r *Runtime) PeerConn(clientID string) Conn { return peerConn{r: r, clientID: clientID} }

// peerConn 是按身份定位连接的动态视图。
type peerConn struct {
	r        *Runtime
	clientID string
}

func (p peerConn) Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error) {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return nil, session.ErrOffline
	}
	return peer.Call(ctx, cmd, payload)
}

func (p peerConn) Send(cmd uint32, payload []byte) error {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return session.ErrOffline
	}
	return peer.Send(cmd, payload)
}

func (p peerConn) ClientID() string { return p.clientID }

// Sender 是与本端连接绑定的出站发送器。
//
// 它把「用哪个连接、怎么编码、怎么关联应答」都收在框架里，业务模块只需要
// 关心命令号与消息：internal/ 下的自研模块因此不必持有 *assembly.Runtime，
// 也不会因为拿不到 Conn 而写出 nil 判断。
//
// 客户端用自身连接；服务端请改用 Router()（按设备定向或广播），
// 这里的 Sender 面向「单连接」的客户端场景——服务端调用会一直返回 ErrOffline。
type Sender = interaction.Sender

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
