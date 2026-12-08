package interaction

import (
	"errors"
	"time"

	"google.golang.org/protobuf/proto"
)

// ErrUnknownCommand 表示编解码遇到未声明的命令号。
var ErrUnknownCommand = errors.New("prism/interaction: unknown command")

// Codec 由生成的协议表实现。
type Codec interface {
	Decode(cmd uint32, payload []byte) (proto.Message, error)
	Encode(cmd uint32, msg proto.Message) ([]byte, error)
}

// Handler 是一次请求的终点：把结果写进 c.Resp 或 c.Err。
type Handler func(c *Context) error

// Next / Middleware 是单层中间件链（只有 typed 一层）。
type Next func(c *Context) error

// Middleware 作用于已解码的报文。
type Middleware interface {
	Handle(c *Context, next Next) error
}

// Pipeline 是一条命令的处理链：解码 → 中间件 → handler → 编码 → Hook。
type Pipeline struct {
	codec   Codec
	handler Handler
	next    Next // 构造期一次性装配好的洋葱链（末端是 handler）
	hook    Hook
}

// NewPipeline 构造管线。
func NewPipeline(codec Codec, handler Handler, mw []Middleware, hook Hook) *Pipeline {
	if hook == nil {
		hook = NopHook{}
	}
	return &Pipeline{codec: codec, handler: handler, next: buildChain(handler, mw), hook: hook}
}

// buildChain 在构造期把中间件套成闭包链，避免每帧重新分配。
// handler 为 nil 时返回 nil（Serve 会在解码前直接返回）。
func buildChain(handler Handler, mw []Middleware) Next {
	if handler == nil {
		return nil
	}
	next := Next(handler)
	for i := len(mw) - 1; i >= 0; i-- {
		m := mw[i]
		inner := next
		next = func(c *Context) error { return m.Handle(c, inner) }
	}
	return next
}

// Serve 执行一次完整处理。
func (p *Pipeline) Serve(c *Context) error {
	if p.handler == nil {
		return nil
	}
	start := time.Now()

	err := p.run(c)
	if err != nil {
		c.Err = err
	}
	p.hook.OnFrame(Event{
		Dir:      "in",
		Cmd:      c.Cmd,
		ClientID: c.ClientID,
		Msg:      MessageName(c.Req),
		Body:     c.Req,
		Dur:      time.Since(start),
		Err:      err,
	})
	return err
}

func (p *Pipeline) run(c *Context) error {
	if c.Req == nil {
		req, err := p.codec.Decode(c.Cmd, c.RawPayload)
		if err != nil {
			return err
		}
		c.Req = req
	}

	handlerErr := p.next(c)

	// 应答编码与 handler 的错误无关：只要 c.Resp 非空就必须编码回包。
	// 业务可以返回 (&pb.Resp{Code: ...}, err) 表达「带错误码的应答」。
	if c.Resp == nil {
		return handlerErr
	}
	// 应答按「应答命令号」编码：信封模式按命令号选择 oneof 分支，
	// 沿用请求的命令号会得到错误的分支类型（应答载荷丢失）。
	replyCmd := c.Cmd
	if r, ok := p.codec.(interface {
		ReplyOf(reqCmd uint32) (uint32, bool)
	}); ok {
		if rc, found := r.ReplyOf(c.Cmd); found {
			replyCmd = rc
		}
	}
	out, err := p.codec.Encode(replyCmd, c.Resp)
	if err != nil {
		if handlerErr != nil {
			return handlerErr
		}
		return err
	}
	c.ReplyRaw = out
	c.Replied = true
	return handlerErr
}

// MessageName 返回消息短名，供观测使用。
func MessageName(m proto.Message) string {
	if m == nil {
		return ""
	}
	return string(m.ProtoReflect().Descriptor().Name())
}
