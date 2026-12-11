package assembly

// 本文件是 Runtime 的身份、任务恢复与失效入口。

import (
	"context"
	"fmt"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// SetJobs 注册可持久化任务运行器。
//
// 注册后框架会自动在两个时机各扫一次：
//   - Start 完成后（进程重启场景）；
//   - 登录/重连成功（onLogin）后（断线恢复场景）。
func (r *Runtime) SetJobs(runner *interaction.JobRunner) {
	r.mu.Lock()
	r.jobs = runner
	r.mu.Unlock()
}

// TryResumeJobs 立即扫描一次持久化任务。
//
// 一般不需要手动调用：框架已在启动与登录时各扫一次。
// 业务在主动推进后想立即重试剩余任务时可以调。
func (r *Runtime) TryResumeJobs(ctx context.Context, owner string) (done, pending int, err error) {
	r.mu.RLock()
	runner := r.jobs
	r.mu.RUnlock()
	if runner == nil {
		return 0, 0, nil
	}
	done, pending, err = runner.TryResume(ctx, owner)
	if err != nil {
		r.log.Warn("job resume failed", "err", err)
		return
	}
	if done+pending > 0 {
		r.log.Info("job resume", "done", done, "pending", pending)
	}
	return
}

// ClientID 返回本端当前使用的客户端身份；服务端没有这个概念，返回空串。
func (r *Runtime) ClientID() string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.cfg.Service.Role != "client" {
		return ""
	}
	return r.cfg.Service.ClientID
}

// SetClientID 更新本端身份，下一次重连生效。
//
// 用于板级配置热重载后终端号变化的场景：先更新身份，再调用 Invalidate
// 触发重连，新连接会以新身份登录。
func (r *Runtime) SetClientID(id string) error {
	if r.cfg.Service.Role != "client" {
		return fmt.Errorf(
			"[prism/assembly:identity] 仅客户端可设置身份（当前 role=%q）-> Hint: server 端身份由对端登录确定", r.cfg.Service.Role)
	}
	if id == "" {
		return fmt.Errorf(
			"[prism/assembly:identity] 身份不能为空 -> Hint: 传入非空 client_id")
	}
	r.mu.Lock()
	r.cfg.Service.ClientID = id
	r.mu.Unlock()
	return nil
}

// Invalidate 主动作废当前客户端会话。
//
// 语义：关闭现有连接（触发 OnOffline 与周期任务暂停），
// 但保留重连循环——重拨并重新登录成功后照常触发 OnOnline 并恢复周期任务。
//
// 典型用途：OTA 安装后需要「会话代号 +1」再按序补报，
// 必须由业务主动断开，而不是等待对端自然断开。
func (r *Runtime) Invalidate(ctx context.Context) error {
	if r.cfg.Service.Role != "client" {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 仅客户端可作废会话（当前 role=%q）-> Hint: server 端由对端断开驱动", r.cfg.Service.Role)
	}
	r.mu.RLock()
	p := r.peer
	r.mu.RUnlock()
	if p == nil {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 当前没有活动会话 -> Hint: 连接尚未建立或已在重连中")
	}
	if err := p.Close(); err != nil {
		return fmt.Errorf(
			"[prism/assembly:invalidate] 关闭会话失败: %w -> Hint: 连接可能已失效，等待重连循环恢复", err)
	}
	return nil
}
