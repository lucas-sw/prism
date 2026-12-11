package assembly

// 本文件是 Runtime 的对端集合与上下线回调。

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/session"
)

// sweepLease 周期性回收空闲超出租约的连接。
func (r *Runtime) sweepLease(ctx context.Context, lease time.Duration) {
	interval := lease / 3
	if interval <= 0 {
		interval = time.Second
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-r.done:
			return
		case now := <-t.C:
			for _, p := range r.peers() {
				idle := p.Idle()
				if idle <= 0 || idle < lease {
					continue
				}
				r.log.Warn("lease expired", "client_id", p.ClientID(), "idle", idle.String())
				_ = p.Fail("lease", nil)
			}
			_ = now
		}
	}
}

// peers 返回当前全部连接（服务端注册表 + 客户端单连接）。
func (r *Runtime) peers() []*session.Peer {
	var out []*session.Peer
	if r.srv != nil {
		out = append(out, r.reg.All()...)
	}
	r.mu.RLock()
	if r.peer != nil {
		out = append(out, r.peer)
	}
	r.mu.RUnlock()
	return out
}

func (r *Runtime) onLogin(p *session.Peer, device string) {
	r.log.Info("online", "client_id", device)

	if r.cfg.Service.Role == "client" {
		// 客户端「连接建立」不等于「登录成功」：
		// 有登录路由时，真正的身份确立发生在收到 LoginAns，
		// 由生成的 onReply 里 Resume + OnLogin（避免重复触发与提前计时）。
		// 没有登录路由的客户端，生成器在 Start 之后自己触发一次。
		return
	}

	// 服务端：首次设备登录解除调度暂停；后续设备登录不能再 Resume，
	// 否则会不断重置服务端自己的周期任务计时，设备一多就永不触发。
	if r.sched.Paused() {
		r.sched.Resume()
	}
	if r.bp.OnOnline != nil {
		r.bp.OnOnline(device)
	}
	// 登录成功后再扫一次：这次带上身份，能激活需要下发的任务。
	//
	// 必须异步：Load 要读盘，跑在 serve 热路径上会阻塞该连接的消息处理；
	// 服务端还会按设备逐次触发，同步执行会放大成 I/O 风暴。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, _, err := r.TryResumeJobs(ctx, device); err != nil && !errors.Is(err, interaction.ErrResumeInFlight) {
			r.log.Warn("job resume failed", "err", err, "client_id", device)
		}
	}()
}

func (r *Runtime) onDisconnect(p *session.Peer) {
	r.sched.Pause() // 断线期间不触发周期任务
	device := p.ClientID()
	reason := p.Reason()
	if reason == "" {
		reason = "eof"
	}
	// 面板类订阅者需要立刻知道设备离线；核心只暴露事件，不持有面板状态。
	r.feed.emitLeave(device)
	r.log.Info("offline", "client_id", device, "reason", reason)
	if device != "" && r.bp.OnOffline != nil {
		r.bp.OnOffline(device)
	}
	if device != "" && r.bp.OnOfflineReason != nil {
		r.bp.OnOfflineReason(device, reason)
	}
}

func (r *Runtime) Peers() []*session.Peer {
	if r.srv != nil {
		return r.srv.Peers()
	}
	r.mu.RLock()
	p := r.peer
	r.mu.RUnlock()
	if p != nil {
		return []*session.Peer{p}
	}
	return nil
}

// To 按设备身份寻址。
func (r *Runtime) To(clientID string) (*session.Peer, bool) { return r.reg.To(clientID) }

// Devices 返回当前已登录设备的身份快照（有序）。
//
// 服务端做「按身份下发」时必须先知道有哪些设备：这里给的就是注册表的
// 一致性快照，业务拿它遍历，再用 Session.Send(clientID, ...) 定向发送。
// 客户端没有注册表，返回 nil。
func (r *Runtime) Devices() []string {
	ids := r.reg.Devices()
	sort.Strings(ids)
	return ids
}

// IsOnline 报告某设备身份当前是否有活跃连接。
func (r *Runtime) IsOnline(clientID string) bool {
	if clientID == "" {
		return false
	}
	p, ok := r.reg.To(clientID)
	if !ok {
		return false
	}
	select {
	case <-p.Done():
		return false
	default:
		return true
	}
}

// Peer 按设备身份取连接；不在线返回 ErrOffline。
func (r *Runtime) Peer(clientID string) (*session.Peer, error) {
	p, ok := r.reg.To(clientID)
	if !ok {
		return nil, session.ErrOffline
	}
	select {
	case <-p.Done():
		return nil, session.ErrOffline
	default:
	}
	return p, nil
}

// Egress 暴露出站能力。
func (r *Runtime) Egress() *interaction.Egress { return r.eg }

// Scheduler 暴露调度器。
func (r *Runtime) Scheduler() *interaction.Scheduler { return r.sched }

// newDefaultLogger 是 bp.Logger 缺省时的日志：JSON 一行一条，直接进采集链路。
// 生成工程自己会传 logger，这里只服务程序化装配。
