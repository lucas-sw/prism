// Package interaction 是 L4 交互层。
//
// 职责：统一 Context、单层中间件管线、Egress、动态 Scheduler。
// 不做：出站洋葱链、内置指标、内置限流、离线队列。
package interaction

import (
	"context"

	"google.golang.org/protobuf/proto"
)

// Conn 是单播收发能力，由 L3 连接实现；Device 提供该连接的身份。
type Conn interface {
	// Call 发送请求并等待应答。关联号由连接自己分配，调用方不可见。
	Call(ctx context.Context, cmd uint32, payload []byte) ([]byte, error)
	// Send 发送单向消息（无关联号）。
	Send(cmd uint32, payload []byte) error
	ClientID() string
}

// Context 是一次交互的统一上下文。
type Context struct {
	Base       context.Context
	Conn       Conn
	ClientID   string
	Cmd        uint32
	Seq        uint64
	RawPayload []byte
	Req        proto.Message
	Resp       proto.Message
	Err        error
	Values     map[string]any
	ReplyRaw   []byte
	Replied    bool // 是否已生成本次应答（空应答也算）
}

// NewContext 构造一次交互上下文。
func NewContext(parent context.Context, conn Conn, clientID string, cmd uint32, seq uint64, payload []byte) *Context {
	if parent == nil {
		parent = context.Background()
	}
	return &Context{
		Base:       parent,
		Conn:       conn,
		ClientID:   clientID,
		Cmd:        cmd,
		Seq:        seq,
		RawPayload: payload,
		Values:     make(map[string]any),
	}
}

// Ctx 返回父 context。
func (c *Context) Ctx() context.Context {
	if c.Base == nil {
		return context.Background()
	}
	return c.Base
}

// Set 写入一个跨中间件值。
func (c *Context) Set(key string, v any) {
	if c.Values == nil {
		c.Values = make(map[string]any)
	}
	c.Values[key] = v
}

// Get 读取一个跨中间件值。
func (c *Context) Get(key string) (any, bool) {
	v, ok := c.Values[key]
	return v, ok
}
