package interaction

import (
	"time"

	"google.golang.org/protobuf/proto"
)

// FuncTask 是通用周期任务：由生成代码声明「发什么、多久发一次」，
// 控制流（定时、重试、暂停）全部留在运行时。
//
// 这样生成的 gen/boot 里不再出现 ticker / goroutine / 重连逻辑，
// 只声明数据。
type FuncTask struct {
	// Label 是任务名（默认取请求消息名）。
	Label string
	// Every 是发送间隔；0 表示只发一次。
	Every time.Duration
	// LoginAfter 是登录成功后延迟多久首次发送；0 表示不等登录、立即开始计时。
	LoginAfter time.Duration
	// Build 构造本轮请求。
	Build func() proto.Message
	// OnReply 处理应答（可为 nil）。
	OnReply func(resp proto.Message, err error)
	// Send 发送一轮请求。
	Send func(ctx *Context, req proto.Message, resp proto.Message) error
	// NewResp 构造应答容器。
	NewResp func() proto.Message
}

// TaskName 实现 Task。
func (t *FuncTask) Name() string { return t.Label }

// Interval 实现 Task。
func (t *FuncTask) Interval() time.Duration { return t.Every }

// LoginDelay 实现可选接口：登录后需要等待多久才首次发送。
func (t *FuncTask) LoginDelay() time.Duration { return t.LoginAfter }

// Once 实现可选接口：只发一次的任务。
func (t *FuncTask) Once() bool { return t.Every == 0 }

// Run 实现 Task：发一轮请求。
func (t *FuncTask) Run(c *Context) error {
	req := t.Build()
	if req == nil {
		return nil
	}
	var resp proto.Message
	if t.NewResp != nil {
		resp = t.NewResp()
	}
	err := t.Send(c, req, resp)
	if t.OnReply != nil {
		t.OnReply(resp, err)
	}
	return err
}
