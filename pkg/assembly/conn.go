package assembly

import (
	"context"

	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
)

// dynConn 是指向「当前活跃连接」的稳定视图。
//
// Service 在整个进程生命周期内只创建一次；断线重连后视图自动指向新连接，
// 调用方无需重建。离线时 Call / Send 返回 session.ErrOffline。
type dynConn struct {
	r        *Runtime
	clientID string // 配置的静态身份，离线时兜底
}

// Conn 是出站连接的稳定视图，与 interaction.Conn 接口一致。
type Conn = interaction.Conn

var _ Conn = dynConn{}

// Call 把调用转发给当前活跃连接。
func (d dynConn) Call(ctx context.Context, cmd uint32, seq uint64, payload []byte) ([]byte, error) {
	p := d.r.currentPeer()
	if p == nil {
		return nil, session.ErrOffline
	}
	return p.Call(ctx, cmd, seq, payload)
}

// Send 把单向帧转发给当前活跃连接。
func (d dynConn) Send(cmd uint32, seq uint64, payload []byte) error {
	p := d.r.currentPeer()
	if p == nil {
		return session.ErrOffline
	}
	return p.Send(cmd, seq, payload)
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

func (p peerConn) Call(ctx context.Context, cmd uint32, seq uint64, payload []byte) ([]byte, error) {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return nil, session.ErrOffline
	}
	return peer.Call(ctx, cmd, seq, payload)
}

func (p peerConn) Send(cmd uint32, seq uint64, payload []byte) error {
	peer, ok := p.r.reg.To(p.clientID)
	if !ok {
		return session.ErrOffline
	}
	return peer.Send(cmd, seq, payload)
}

func (p peerConn) ClientID() string { return p.clientID }
