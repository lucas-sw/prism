package assembly

// 本文件是客户端重连循环。

import (
	"context"
	"time"

	"github.com/lucas-sw/prism/pkg/session"
)

func (r *Runtime) reconnectLoop(ctx context.Context, build func(*session.Peer) map[uint32]session.HandlerFunc) {
	backoff := r.cfg.Service.ReconnectEvery
	base := backoff
	for {
		r.mu.RLock()
		p := r.peer
		r.mu.RUnlock()
		if p != nil {
			select {
			case <-ctx.Done():
				return
			case <-p.Done():
			}
			// 断连：补齐离线回调与调度暂停，语义与首连断开一致。
			r.onDisconnect(p)
			r.log.Warn("disconnect", "client_id", p.ClientID(), "retry_in", backoff.String())
		}
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(backoff):
			}
			// 每次重连都读最新身份：SetClientID 后经 Invalidate 重连即生效。
			r.mu.RLock()
			clientID := r.cfg.Service.ClientID
			r.mu.RUnlock()
			np, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wire, r.protocol, clientID, build)
			if err != nil {
				backoff *= 2
				if backoff > 5*time.Second {
					backoff = 5 * time.Second
				}
				r.log.Warn("reconnect failed", "err", err, "next_in", backoff.String())
				continue
			}
			r.mu.Lock()
			r.peer = np
			r.mu.Unlock()
			backoff = base
			r.log.Info("reconnected", "addr", r.cfg.Service.Addr, "client_id", np.ClientID())
			if r.bp.OnReconnect != nil {
				if err := r.bp.OnReconnect(ctx, np); err != nil {
					// 重新登录失败：保持周期任务暂停，丢弃这次连接继续退避重连。
					r.log.Warn("relogin failed", "err", err, "next_in", backoff.String())
					_ = np.Close()
					continue
				}
			}
			// 重连（含重新登录）完成：与首连登录成功走同一条上线路径，
			// 保证业务在重连后仍能收到 OnOnline 并恢复周期任务。
			r.onLogin(np, np.ClientID())
			break
		}
	}
}

// dynConn 是指向「当前活跃连接」的稳定视图。
//
// Service 在整个进程生命周期内只创建一次；断线重连后视图自动指向新连接，
// 调用方无需重建。离线时 Call / Send 返回 session.ErrOffline。
