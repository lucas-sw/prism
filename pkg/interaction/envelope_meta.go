package interaction

import "context"

// 本文件提供信封元信息向业务层的只读透传。
//
// 目的：让业务层（service/<group>）无需引用任何信封/Packet 类型，
// 也能在需要时读到命令号、关联号与终端 ID。

// EnvelopeMeta 是从信封中提取的只读元信息。
//
// 会话层（L3）只关心 Cmd/ReqID/IsResp；终端 ID 与状态码属于业务协议概念，
// 由上层 codec 解析后经本结构透传给业务，避免污染 L3。
type EnvelopeMeta struct {
	Cmd       uint32
	ReqID     uint32
	SrcTermID uint32
	DstTermID uint32
	Code      int32
}

type envelopeMetaKey struct{}

// WithEnvelopeMeta 把元信息注入 context，返回派生的 context。
//
// 供编排层在进入 Handler 之前调用；业务层通过 EnvelopeMetaFrom 读取。
func WithEnvelopeMeta(ctx context.Context, meta EnvelopeMeta) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	return context.WithValue(ctx, envelopeMetaKey{}, meta)
}

// EnvelopeMetaFrom 从 context 取回元信息。
//
// 未注入信封（未启用 [envelope]）时返回零值与 false，调用方据此判断可用性。
func EnvelopeMetaFrom(ctx context.Context) (EnvelopeMeta, bool) {
	if ctx == nil {
		return EnvelopeMeta{}, false
	}
	meta, ok := ctx.Value(envelopeMetaKey{}).(EnvelopeMeta)
	if !ok {
		return EnvelopeMeta{}, false
	}
	return meta, true
}

// Meta 返回本次交互的信封元信息。
//
// 等价于 EnvelopeMetaFrom(c.Ctx())，便于在 Controller/Service 中直接调用。
func (c *Context) Meta() (EnvelopeMeta, bool) {
	if c == nil {
		return EnvelopeMeta{}, false
	}
	return EnvelopeMetaFrom(c.Ctx())
}

// EnvelopeMetaProvider 由信封编解码器实现，用于向业务层透传业务字段
// （终端地址、状态码等）。
//
// 定义在 L4 而非 L3：会话层不认识这些概念，装配层按需做类型断言。
// 返回 ok=false 表示本信封不提供额外元信息。
type EnvelopeMetaProvider interface {
	EnvelopeMetaOf(cmd uint32, reqID uint32, raw any) (EnvelopeMeta, bool)
}
