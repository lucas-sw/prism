package session_test

import (
	"testing"

	"github.com/lucas-sw/prism/pkg/session"
)

func TestTableMatcherExplicit(t *testing.T) {
	m := session.NewTableMatcher(map[uint32]uint32{0x00: 0x80, 0x03: 0x83, 0x06: 0, 0x0C: 0x8C, 0xCC: 0x4C, 0xCF: 0x4F})

	cases := []struct {
		req, reply uint32
	}{
		{0x00, 0x80},
		{0x03, 0x83},
		{0x0C, 0x8C},
		{0xCC, 0x4C},
		{0xCF, 0x4F},
	}
	for _, c := range cases {
		if m.IsReply(c.req) {
			t.Fatalf("0x%02X must not be a reply", c.req)
		}
		if !m.IsReply(c.reply) {
			t.Fatalf("0x%02X must be a reply", c.reply)
		}
		gotReq, ok := m.RequestOf(c.reply)
		if !ok || gotReq != c.req {
			t.Fatalf("RequestOf(0x%02X) = 0x%02X,%v", c.reply, gotReq, ok)
		}
		gotReply, ok := m.ReplyOf(c.req)
		if !ok || gotReply != c.reply {
			t.Fatalf("ReplyOf(0x%02X) = 0x%02X,%v", c.req, gotReply, ok)
		}
	}

	// 未知命令既不是请求也不是应答
	if m.IsReply(0x77) {
		t.Fatal("unknown cmd must not be a reply")
	}
	if _, ok := m.ReplyOf(0x77); ok {
		t.Fatal("unknown cmd must not have a reply")
	}
}

// TestSendOneWay 单向命令（无应答）应能正常发送。
func TestSendOneWay(t *testing.T) {
	m := session.NewTableMatcher(map[uint32]uint32{0x10: 0})
	if !m.IsRequest(0x10) {
		t.Fatal("0x10 should be a request")
	}
	if m.IsReply(0x10) {
		t.Fatal("0x10 should not be a reply")
	}
	if _, ok := m.ReplyOf(0x10); ok {
		t.Fatal("0x10 has no reply")
	}
}
