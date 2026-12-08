package interaction

import (
	"time"

	"google.golang.org/protobuf/proto"
)

// TaskSpec 声明一条周期任务：发什么、多久发一次、走哪种收发模型。
//
// 生成物只填数据，不再手写 FuncTask 的闭包样板；
// 装配逻辑（闭包、命令号注入、应答回调）统一在这里完成。
type TaskSpec struct {
	// Label 是任务名（默认取路由 name），用于调度器的 SetInterval/启停。
	Label string
	// Cmd 是这条任务的命令号。
	Cmd uint32
	// Every 是发送间隔；0 表示只发一次。
	Every int64
	// LoginAfter 是登录成功后延迟多久首次发送（纳秒）；0 表示不等登录。
	LoginAfter int64
	// Build 构造本轮请求。
	Build func() proto.Message
	// NewResp 构造应答容器；nil 表示只发不收（send-only）。
	NewResp func() proto.Message
}

// SendFunc 发送一轮请求；resp 为 nil 表示单向。
type SendFunc func(c *Context, cmd uint32, req, resp proto.Message) error

// ReplyFunc 在收到应答或失败后回调（cmd 用于区分命令）。
type ReplyFunc func(cmd uint32, resp proto.Message, err error)

// NewTasks 把声明表装配成可注册的周期任务。
//
// send 由生成物提供（客户端用自身连接，服务端逐连接广播）；
// onReply 直接接业务的生命周期回调，业务无需关心闭包细节。
func NewTasks(specs []TaskSpec, send SendFunc, onReply ReplyFunc) []Task {
	out := make([]Task, 0, len(specs))
	for _, s := range specs {
		s := s
		out = append(out, &FuncTask{
			Label:      s.Label,
			Every:      time.Duration(s.Every),
			LoginAfter: time.Duration(s.LoginAfter),
			Build:      s.Build,
			NewResp:    s.NewResp,
			Send: func(c *Context, req, resp proto.Message) error {
				return send(c, s.Cmd, req, resp)
			},
			OnReply: func(resp proto.Message, err error) {
				if onReply != nil {
					onReply(s.Cmd, resp, err)
				}
			},
		})
	}
	return out
}
