package session

import (
	"context"
)

// ErrorResponder 可选：当 handler 返回 (nil, err) 时，决定是否构造协议错误应答发回对端。
//
// 返回 resp == nil 表示保持默认行为（不回包）。默认未配置。
// 只在「有应答预期」的入站请求发生 err != nil && reply == nil 时触发；
// 单向通知从不回包。
//
// resp 会被 EncodeReply 编码成线上的载荷字节。
type ErrorResponder func(ctx context.Context, reqCmd uint32, req any, err error) (respCmd uint32, resp any)

// ReplyEncoder 把应答消息编码成线上载荷。
//
// 会话层不 import protobuf（架构红线），编码函数由装配层（生成代码）注入。
type ReplyEncoder func(cmd uint32, msg any) ([]byte, error)

// SetErrorResponder 注册错误应答钩子；传 nil 表示清除。
func (p *Peer) SetErrorResponder(fn ErrorResponder) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.errResponder = fn
}

// errorResponder 读取当前钩子。
func (p *Peer) errorResponder() ErrorResponder {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.errResponder
}
