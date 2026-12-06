package engine

import (
	"context"
	"fmt"
	"time"

	"github.com/lucas-sw/prism/pkg/assembly"
)

// RunOptions 是一次运行的参数。
type RunOptions struct {
	Adapter    Adapter
	Flow       *Flow
	Addr       string
	ClientID   string
	BaseConfig assembly.Config
}

// Run 完整执行一次：起沙箱 → 跑 Flow → 停机 → 返回报告。
func Run(ctx context.Context, o RunOptions) (*Report, []Event, error) {
	if o.Addr == "" {
		o.Addr = "127.0.0.1:0"
	}
	if o.ClientID == "" {
		o.ClientID = "TEST-001"
	}

	sb := NewSandbox(o.Adapter, o.Flow.Topology, o.Addr, o.ClientID)
	if err := sb.Start(o.BaseConfig); err != nil {
		sb.Stop()
		return nil, nil, err
	}
	defer sb.Stop()

	// 拓扑要求至少一侧已启动
	if o.Flow.Topology == "loopback" && sb.Peer() == nil {
		waitFor(2*time.Second, func() bool { return sb.Peer() != nil })
	}

	runner := NewRunner(sb, o.Flow, o.BaseConfig)
	rep := runner.Run(ctx)
	return rep, sb.Events(), nil
}

func waitFor(d time.Duration, cond func() bool) {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// Summary 返回一行结论。
func (r *Report) Summary() string {
	return fmt.Sprintf("flow=%s steps=%d passed=%d failed=%d elapsed=%.1fs",
		r.Flow, len(r.Steps), r.Passed, r.Failed, r.Elapsed)
}

// OK 表示全部通过。
func (r *Report) OK() bool { return r.Failed == 0 }
