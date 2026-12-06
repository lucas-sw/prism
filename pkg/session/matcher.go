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

// TableMatcher 用显式配对表判定应答：每条命令自己声明收发关系。
//
// 不使用掩码，因此任意命令号组合都能表达。
type TableMatcher struct {
	requests  map[uint32]struct{} // 全部请求号
	replyOf   map[uint32]uint32   // 请求号 → 应答号
	requestOf map[uint32]uint32   // 应答号 → 请求号
}

// NewTableMatcher 由「请求号 → 应答号」表构造；配对为 0 表示该请求无应答。
func NewTableMatcher(pairs map[uint32]uint32) *TableMatcher {
	m := &TableMatcher{
		requests:  make(map[uint32]struct{}, len(pairs)),
		replyOf:   make(map[uint32]uint32, len(pairs)),
		requestOf: make(map[uint32]uint32, len(pairs)),
	}
	for req, resp := range pairs {
		m.requests[req] = struct{}{}
		if resp != 0 {
			m.replyOf[req] = resp
			m.requestOf[resp] = req
		}
	}
	return m
}

func (m *TableMatcher) isRequest(cmd uint32) bool {
	_, ok := m.requests[cmd]
	return ok
}

// IsRequest 判断命令号是否为已声明的请求。
func (m *TableMatcher) IsRequest(cmd uint32) bool { return m.isRequest(cmd) }

// IsReply 实现 Matcher。
func (m *TableMatcher) IsReply(cmd uint32) bool {
	if m.isRequest(cmd) {
		return false
	}
	_, ok := m.requestOf[cmd]
	return ok
}

// RequestOf 实现 Matcher。
func (m *TableMatcher) RequestOf(replyCmd uint32) (uint32, bool) {
	req, ok := m.requestOf[replyCmd]
	return req, ok
}

// ReplyOf 实现 Matcher。
func (m *TableMatcher) ReplyOf(reqCmd uint32) (uint32, bool) {
	resp, ok := m.replyOf[reqCmd]
	return resp, ok
}

// String 便于诊断。
func (m *TableMatcher) String() string {
	return fmt.Sprintf("TableMatcher(requests=%d, pairs=%d)", len(m.requests), len(m.replyOf))
}
