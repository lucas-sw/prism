package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/lucas-sw/prism/pkg/assembly"
)

// StepResult 是一步的执行结果。
type StepResult struct {
	Index   int     `json:"index"`
	At      float64 `json:"at"`
	Do      string  `json:"do"`
	Cmd     string  `json:"cmd"`
	From    string  `json:"from"`
	Status  string  `json:"status"` // pass | fail | skip
	Detail  string  `json:"detail"`
	Sent    int     `json:"sent"`
	Replied int     `json:"replied"`
}

// Report 是一次运行的完整报告。
type Report struct {
	RunID   string       `json:"run_id"`
	Flow    string       `json:"flow"`
	Started time.Time    `json:"started"`
	Elapsed float64      `json:"elapsed_s"`
	Steps   []StepResult `json:"steps"`
	Passed  int          `json:"passed"`
	Failed  int          `json:"failed"`
}

// Runner 按 Flow 驱动沙箱。
type Runner struct {
	sb   *Sandbox
	flow *Flow
	cfg  assembly.Config
}

// NewRunner 创建执行器。
func NewRunner(sb *Sandbox, f *Flow, cfg assembly.Config) *Runner {
	return &Runner{sb: sb, flow: f, cfg: cfg}
}

// Run 执行整份 Flow，返回报告。
func (r *Runner) Run(ctx context.Context) *Report {
	rep := &Report{RunID: r.sb.RunID, Flow: r.flow.Name, Started: time.Now()}
	start := time.Now()

	// 等待连接就绪
	if r.flow.Topology == "loopback" {
		for i := 0; i < 100 && r.sb.Peer() == nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	}

	for i, st := range r.flow.Steps {
		wait := time.Until(start.Add(time.Duration(st.At * float64(time.Second))))
		if wait > 0 {
			select {
			case <-ctx.Done():
				rep.Steps = append(rep.Steps, StepResult{Index: i, At: st.At, Do: st.Do, Cmd: st.Cmd, Status: "skip", Detail: "取消"})
				continue
			case <-time.After(wait):
			}
		}
		res := r.step(ctx, i, st)
		rep.Steps = append(rep.Steps, res)
		if res.Status == "pass" {
			rep.Passed++
		} else if res.Status == "fail" {
			rep.Failed++
		}
		if st.Do == "stop" {
			break
		}
	}

	rep.Elapsed = time.Since(start).Seconds()
	return rep
}

func (r *Runner) step(ctx context.Context, idx int, st Step) StepResult {
	res := StepResult{Index: idx, At: st.At, Do: st.Do, Cmd: st.Cmd, From: st.From}
	switch st.Do {
	case "login":
		res.Status, res.Detail = r.doLogin(ctx)
	case "send", "remote":
		res.Status, res.Detail, res.Sent, res.Replied = r.doSend(ctx, st)
	case "wait":
		d := time.Duration(st.At) * 0
		_ = d
		res.Status, res.Detail = "pass", "等待结束"
	case "assert":
		res.Status, res.Detail = r.doAssert(st)
	case "stop":
		res.Status, res.Detail = "pass", "流程结束"
	default:
		res.Status, res.Detail = "skip", "未知动作"
	}
	return res
}

func (r *Runner) doLogin(ctx context.Context) (string, string) {
	if r.sb.Peer() == nil {
		return "fail", "没有可用的客户端连接"
	}
	if _, err := r.sb.Peer().Call(ctx, r.sb.Adapter.LoginCmd(), 0, nil); err != nil {
		return "fail", "登录失败: " + err.Error()
	}
	return "pass", "登录成功"
}

func (r *Runner) doSend(ctx context.Context, st Step) (string, string, int, int) {
	sent, replied := 0, 0
	cmd := findCmd(r.sb.Adapter.Commands(), st.Cmd)
	if cmd == nil {
		return "fail", fmt.Sprintf("未知命令 %q", st.Cmd), 0, 0
	}

	timeout := 5.0
	if st.Expect != nil && st.Expect.Timeout > 0 {
		timeout = st.Expect.Timeout
	}
	callCtx, cancel := context.WithTimeout(ctx, time.Duration(timeout*float64(time.Second)))
	defer cancel()

	var err error
	if st.From == "client" {
		err = r.sb.Adapter.ClientCall(callCtx, r.sb.Client, cmd.Code, r.sb.Adapter.NewMessage(cmd.Code))
	} else {
		peer := r.sb.Server.Peers()
		if len(peer) == 0 {
			return "fail", "服务端没有可用连接", 0, 0
		}
		err = r.sb.Adapter.ServerCall(callCtx, r.sb.Server, peer[0], cmd.Code, r.sb.Adapter.NewMessage(cmd.Code))
	}
	sent++
	if err == nil {
		replied++
	}

	switch {
	case st.Expect != nil && st.Expect.NoReply:
		if err != nil {
			return "fail", "期望单向发送成功，实际: " + err.Error(), sent, replied
		}
		return "pass", "单向发送完成", sent, replied
	case st.Expect != nil && st.Expect.Reply:
		if err != nil {
			return "fail", "期望收到应答，实际: " + err.Error(), sent, replied
		}
		return "pass", "收到应答", sent, replied
	default:
		if err != nil {
			return "fail", err.Error(), sent, replied
		}
		return "pass", "发送完成", sent, replied
	}
}

func findCmd(cmds []Command, name string) *Command {
	for i := range cmds {
		if cmds[i].Name == name {
			return &cmds[i]
		}
	}
	return nil
}
