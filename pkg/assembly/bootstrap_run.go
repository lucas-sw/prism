package assembly

// 本文件是 Runtime 的启动/停止与租约清理。

import (
	"context"
	"fmt"
	"strconv"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/log"
	"github.com/lucas-sw/prism/pkg/observe"
	"github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/pkg/trace"
	"google.golang.org/protobuf/proto"
)

// Start 是唯一的网络副作用点。
func (r *Runtime) Start(ctx context.Context) error {
	build := func(p *session.Peer) map[uint32]session.HandlerFunc {
		if r.bp.SetupPeer != nil {
			r.bp.SetupPeer(p)
		}
		// 错误应答钩子与处理结果日志（默认都不启用）。
		//
		// 声明了 bind 的服务自动挂 LoginErrorResponder：登录身份被拒时
		// 必须把原因回给客户端，否则客户端只看到连接消失（peer offline）。
		// 业务显式配置的 ErrorResponder 优先。
		if r.bp.ErrorResponder != nil {
			p.SetErrorResponder(r.bp.ErrorResponder)
		} else if r.bp.LoginBind != nil || currentLoginReject() != nil {
			p.SetErrorResponder(LoginErrorResponder)
		}
		// 注入编码器：session 层不 import protobuf，编码由本层提供。
		p.SetReplyEncoder(func(cmd uint32, msg any) ([]byte, error) {
			m, ok := msg.(proto.Message)
			if !ok {
				return nil, fmt.Errorf("assembly: reply is not a proto.Message")
			}
			return r.protocol.Encode(cmd, m)
		})
		p.SetServeObserver(func(res session.ServeResult) {
			attrs := []any{
				"dir", "in", "cmd", fmt.Sprintf("0x%02X", res.Cmd),
				"seq", res.Seq, "client_id", res.ClientID,
				"outcome", res.Outcome, "reply_sent", res.ReplySent,
			}
			if res.Err != "" {
				attrs = append(attrs, "err", res.Err)
			}
			r.log.Info("serve", attrs...)
		})
		// 入站应答不经过 pipeline，这里补观测事件。
		p.SetObserver(func(f session.Frame) {
			var body proto.Message
			if msg, err := r.protocol.Decode(f.Cmd, f.Payload); err == nil {
				body = msg
			}
			r.hook.OnFrame(interaction.Event{
				Dir: "in", Cmd: f.Cmd, ClientID: f.ClientID,
				Msg: interaction.MessageName(body), Body: body,
			})
		})
		// 连接级上下文：断线或运行时关闭时取消。
		//
		// 入站请求的 ctx 挂在这里，业务把 ctx 交给 goroutine（OTA 下载、
		// 进度上报）后，靠 ctx.Done() 就能感知连接消失，而不只是等 Send 报错。
		peerCtx, peerCancel := context.WithCancel(context.Background())
		go func() {
			select {
			case <-p.Done():
			case <-r.done:
			}
			peerCancel()
			r.onDisconnect(p)
		}()
		m := make(map[uint32]session.HandlerFunc, len(r.pipes))
		for cmd := range r.pipes {
			cmd := cmd
			m[cmd] = func(parent context.Context, f session.Frame) ([]byte, error) {
				start := time.Now()
				pipe := r.pipes[f.Cmd]
				if pipe == nil {
					return nil, interaction.ErrUnknownCommand
				}
				// 登录前只放行登录帧：身份没登记就做业务，等于在无法寻址的
				// 连接上执行，回包与定向推送都会失败。声明 bind 的服务端默认开启。
				if r.bp.RequireLogin && f.Cmd != r.bp.LoginCmd && p.ClientID() == "" {
					err := fmt.Errorf("%w: 命令 0x%02X 在登录前被拒绝 -> Hint: 连接建立后先发登录帧（cmd 0x%02X）",
						ErrRequireLogin, f.Cmd, r.bp.LoginCmd)
					r.log.Warn("pre-login frame rejected", "cmd", fmt.Sprintf("0x%02X", f.Cmd), "err", err)
					return nil, session.Fatal(err)
				}
				// 每帧一个 trace id：同一次请求里的 DB / 缓存 / 代理日志共享它。
				// 上游已带 trace 时沿用；否则以连接级 ctx 为父，保证断线可取消。
				base := parent
				if trace.From(base) == "" {
					base = peerCtx
				}
				reqCtx, traceID := trace.Ensure(base)
				// 关联号在 L3 是字符串（可能为空），观测面用 uint64：
				// 解析失败按 0 处理，仅影响日志，不参与配对。
				seqNo, _ := strconv.ParseUint(f.Seq, 10, 64)
				c := interaction.NewContext(reqCtx, p, f.ClientID, f.Cmd, seqNo, f.Payload)
				// 把调度器挂到上下文：业务可在 handler 内调整周期任务频率。
				c.Base = interaction.WithScheduler(c.Base, r.sched)
				// handler 返回错误不代表没有应答：业务可以用
				// (&pb.Res{Ok:false}, err) 表达「带失败标记的应答」。
				// 因此只要已经编码出 ReplyRaw，就必须把它交给会话层发送。
				serveErr := pipe.Serve(c)
				// 入站请求的观测：trace + 命令 + 耗时 + 结果。
				// 默认 DEBUG，只有慢请求或出错才由 Hook 升级。
				if observe.Active() {
					observe.Emit(observe.Op{
						Component: "session",
						Name:      "handle",
						TraceID:   traceID,
						Duration:  time.Since(start),
						Err:       serveErr,
						Level:     log.Debug,
						Slow:      200 * time.Millisecond,
						Fields: []log.Field{
							log.Str("cmd", fmt.Sprintf("0x%02X", f.Cmd)),
							log.Str("client_id", p.ClientID()),
							log.Uint64("seq", seqNo),
						},
					})
				}
				// 用 nil 判断「没有编码出应答」，不能用 len==0：
				// bool-only 应答的失败态正好是「编码成功但零字节」。
				if serveErr != nil && c.ReplyRaw == nil {
					return nil, serveErr
				}
				if cmd == r.bp.LoginCmd && c.Err == nil {
					// 身份来源优先级：入站帧（可读信封） > 业务消息字段。
					var key string
					if r.bp.LoginKeyFrame != nil {
						key = r.bp.LoginKeyFrame(f)
					} else if r.bp.LoginKey != nil && c.Req != nil {
						key = r.bp.LoginKey(c.Req)
					}
					// 防呆：身份缺失或非法时登录失败，绝不静默跳过绑定。
					//
					// 静默跳过会让这台连接「看似在线、实则无法寻址」：
					// 服务端 Session.SendNoReply(id, ...) 永远返回 ErrOffline，
					// 而客户端以为登录成功，两边都没有任何报错。
					if err := r.bindPeer(p, key); err != nil {
						r.log.Warn("login rejected", "cmd", fmt.Sprintf("0x%02X", f.Cmd), "err", err)
						// 不在处理器里关连接：那里的连接仍然可写。
						//
						// 处理器返回 error 后，会话层才走关闭流程——它先把
						// ErrorResponder 构造的失败应答写出去，再关闭连接。
						// 提前 Close 会让客户端只看到连接消失，收不到拒绝原因。
						// Fatal 让会话层回包后再关闭，客户端能立刻拿到失败原因。
						return nil, session.Fatal(err)
					}
				}
				if c.Replied {
					if replyCmd, ok := r.protocol.ReplyOf(f.Cmd); ok {
						var body proto.Message
						if msg, err := r.protocol.Decode(replyCmd, c.ReplyRaw); err == nil {
							body = msg
						}
						r.hook.OnFrame(interaction.Event{
							Dir: "out", Cmd: replyCmd, ClientID: p.ClientID(),
							Msg: interaction.MessageName(body), Body: body, Dur: time.Since(start),
						})
					}
				}
				return c.ReplyRaw, serveErr
			}
		}
		return m
	}

	r.banner()

	switch r.cfg.Service.Role {
	case "server":
		srv, err := session.ListenWith(r.reg, r.transport, r.cfg.Service.Addr, r.wire, r.protocol, build)
		if err != nil {
			return fmt.Errorf("step start: %w", err)
		}
		r.srv = srv
		r.sched.Start()
		r.sched.Pause() // 登录成功前不跑定时任务
		r.log.Info("listen", "addr", srv.Addr(), "role", "server")
		if r.bp.OnListen != nil {
			r.bp.OnListen(srv.Addr())
		}
	case "client":
		peer, err := session.Dial(r.transport, r.cfg.Service.Addr, r.wire, r.protocol, r.cfg.Service.ClientID, build)
		if err != nil {
			// 配置了重连时，首次拨号失败不是致命错误：
			// 记录告警后交给重连循环持续退避，直到对端就绪或 ctx 取消。
			if r.cfg.Service.ReconnectEvery <= 0 {
				return fmt.Errorf("step start: %w", err)
			}
			r.log.Warn("dial failed, will retry", "addr", r.cfg.Service.Addr, "err", err)
		} else {
			r.mu.Lock()
			r.peer = peer
			r.mu.Unlock()
			r.log.Info("dial", "addr", r.cfg.Service.Addr, "role", "client", "client_id", r.cfg.Service.ClientID)
		}
		r.sched.Start()
		// 未完成登录前不跑周期任务；有 OnReconnect（即需要登录）时先暂停，
		// 由 OnReconnect 在重新登录成功后恢复。
		if r.bp.OnReconnect != nil {
			r.sched.Pause()
		}
		// 客户端启用租约时必须有重连：租约到期会关闭连接，
		// 没有重连循环就再也不会重新登录。
		if r.bp.Lease > 0 && r.cfg.Service.ReconnectEvery <= 0 {
			r.cfg.Service.ReconnectEvery = r.bp.Lease
			r.log.Warn("lease enabled without reconnect, auto reconnect", "interval", r.cfg.Service.ReconnectEvery.String())
		}
		if r.cfg.Service.ReconnectEvery > 0 {
			go r.reconnectLoop(ctx, build)
		}
	default:
		return fmt.Errorf("step start: unsupported role %q", r.cfg.Service.Role)
	}
	if r.observe != nil {
		if err := r.observe.start(r.cfg.UI.Addr, r.log); err != nil {
			return err
		}
	}
	// 进程重启后先扫一次：此时可能还没连上，业务可以只恢复本地状态。
	_, _, _ = r.TryResumeJobs(ctx, "")
	if r.bp.Lease > 0 {
		go r.sweepLease(ctx, r.bp.Lease)
	}
	return nil
}

// sweepLease 周期性回收空闲超出租约的连接。

// Shutdown 有序关闭：停止接收 → 等待在途 → 停止调度 → 跑关闭钩子 → 关闭连接。
//
// 关闭钩子排在连接关闭之前：业务可以趁连接还在，把最后一批通知发出去。
func (r *Runtime) Shutdown(ctx context.Context) error {
	defer func() {
		if r.unobserve != nil {
			r.unobserve()
		}
	}()
	// 先取消全部连接级上下文：业务长任务（OTA 下载、进度上报）在此之前拿到
	// 通知就能收尾，而不是等连接被硬关。
	r.doneOnce.Do(func() { close(r.done) })
	if r.observe != nil {
		r.observe.close(ctx)
	}
	if r.srv != nil {
		_ = r.srv.StopAccept()
		if err := r.srv.Drain(ctx); err != nil {
			_ = r.srv.CloseAll()
			return err
		}
	}
	r.sched.Stop()
	hookErr := r.runCloseHooks()
	if r.srv != nil {
		if err := r.srv.CloseAll(); err != nil {
			return err
		}
		return hookErr
	}
	if r.peer != nil {
		if err := r.peer.Close(); err != nil {
			return err
		}
		return hookErr
	}
	return hookErr
}
