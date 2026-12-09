package interaction

import "time"

// NewTask 构造一条由运行时驱动的任务。
//
// interval <= 0 表示「连接建立后只执行一次」，其余按周期重复。
// 任务名用于 Scheduler 的 SetInterval/SetEnabled 与 ctx.SetTimer。
func NewTask(name string, interval time.Duration, run func(c *Context) error) Task {
	return &funcTask{name: name, interval: interval, run: run}
}

// funcTask 是 NewTask 的实现：只持有名字、周期与执行体。
type funcTask struct {
	name     string
	interval time.Duration
	run      func(c *Context) error
}

// Name 实现 Task。
func (t *funcTask) Name() string { return t.name }

// Interval 实现 Task。
func (t *funcTask) Interval() time.Duration { return t.interval }

// Run 实现 Task。
func (t *funcTask) Run(c *Context) error {
	if t.run == nil {
		return nil
	}
	return t.run(c)
}
