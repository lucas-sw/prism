package assembly

import (
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// stubProtocol 是测试用协议表：请求号集合 + 字节↔StringValue 编解码。
type stubProtocol struct {
	mask uint32
	reqs map[uint32]struct{}
}

func newStub(mask uint32, reqs ...uint32) *stubProtocol {
	p := &stubProtocol{mask: mask, reqs: make(map[uint32]struct{}, len(reqs))}
	for _, r := range reqs {
		p.reqs[r] = struct{}{}
	}
	return p
}

func (p *stubProtocol) isReq(cmd uint32) bool { _, ok := p.reqs[cmd]; return ok }

func (p *stubProtocol) IsReply(cmd uint32) bool {
	return !p.isReq(cmd) && p.isReq(cmd^p.mask)
}

func (p *stubProtocol) RequestOf(replyCmd uint32) (uint32, bool) {
	if !p.IsReply(replyCmd) {
		return 0, false
	}
	return replyCmd ^ p.mask, true
}

func (p *stubProtocol) ReplyOf(reqCmd uint32) (uint32, bool) {
	if !p.isReq(reqCmd) {
		return 0, false
	}
	return reqCmd ^ p.mask, true
}

func (p *stubProtocol) Decode(_ uint32, payload []byte) (proto.Message, error) {
	return wrapperspb.String(string(payload)), nil
}

func (p *stubProtocol) Encode(_ uint32, msg proto.Message) ([]byte, error) {
	return []byte(msg.(*wrapperspb.StringValue).Value), nil
}

func (p *stubProtocol) Seq(_ uint32, msg proto.Message) uint64 {
	if s, ok := msg.(*wrapperspb.StringValue); ok {
		return uint64(len(s.Value))
	}
	return 0
}
