package session

import "fmt"

// Matcher 判定应答关系。实现必须只依赖命令号，不解析载荷。
type Matcher interface {
	// IsReply 判断该命令号是否是应答。
	IsReply(cmd uint32) bool
	// RequestOf 返回应答号对应的请求号。
	RequestOf(replyCmd uint32) (reqCmd uint32, ok bool)
	// ReplyOf 返回请求号对应的应答号。
	ReplyOf(reqCmd uint32) (replyCmd uint32, ok bool)
}

// MaskMatcher 用异或掩码判定应答：
//
//	resp_cmd = req_cmd ^ Mask（0x80 时 0xCC ^ 0x80 == 0x4C）
//
// 仅靠掩码无法区分「请求」与「应答」，因此必须同时提供请求命令号集合：
// IsReply(c) 为真当且仅当 c^Mask 是已知请求，且 c 本身不是已知请求。
type MaskMatcher struct {
	Mask     uint32
	Requests map[uint32]struct{}
}

// NewMaskMatcher 由请求命令号列表构造。
func NewMaskMatcher(mask uint32, requests ...uint32) *MaskMatcher {
	m := &MaskMatcher{Mask: mask, Requests: make(map[uint32]struct{}, len(requests))}
	for _, c := range requests {
		m.Requests[c] = struct{}{}
	}
	return m
}

func (m *MaskMatcher) isRequest(cmd uint32) bool {
	_, ok := m.Requests[cmd]
	return ok
}

// IsReply 实现 Matcher。
func (m *MaskMatcher) IsReply(cmd uint32) bool {
	if m.isRequest(cmd) {
		return false
	}
	return m.isRequest(cmd ^ m.Mask)
}

// RequestOf 实现 Matcher。
func (m *MaskMatcher) RequestOf(replyCmd uint32) (uint32, bool) {
	if !m.IsReply(replyCmd) {
		return 0, false
	}
	return replyCmd ^ m.Mask, true
}

// ReplyOf 实现 Matcher。
func (m *MaskMatcher) ReplyOf(reqCmd uint32) (uint32, bool) {
	if !m.isRequest(reqCmd) {
		return 0, false
	}
	return reqCmd ^ m.Mask, true
}

// String 便于诊断。
func (m *MaskMatcher) String() string {
	return fmt.Sprintf("MaskMatcher(mask=0x%02X, requests=%d)", m.Mask, len(m.Requests))
}
