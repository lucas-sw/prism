package session_test

// 本文件锁定 FlatHeaderCodec 的线格式。
//
// 这些字节序列一旦变化就是破坏性变更：旧客户端与新服务端将无法通信，
// 且编译期不会报错。此处用固定字节断言防止无意漂移。

import (
	"bytes"
	"testing"

	"github.com/lucas-sw/prism/pkg/session"
)

// TestFlatHeaderWireFormatStable 锁定 21 字节头布局。
//
//	0       1  flags（bit0 = IsResp）
//	1       4  cmd
//	5       4  req_id
//	9       12 reserved（不透明）
//	21      ... payload
func TestFlatHeaderWireFormatStable(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)

	h := session.Header{
		Cmd:      0x11,
		ReqID:    7,
		IsResp:   false,
		Reserved: []byte{1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0},
	}
	got, err := c.EncodeHeader(h, []byte("hi"))
	if err != nil {
		t.Fatal(err)
	}

	want := []byte{
		0x00,                   // flags：请求
		0x00, 0x00, 0x00, 0x11, // cmd
		0x00, 0x00, 0x00, 0x07, // req_id
		1, 0, 0, 0, 2, 0, 0, 0, 3, 0, 0, 0, // reserved（不透明）
		'h', 'i', // payload
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("线格式已变更，破坏兼容：\n got = % x\nwant = % x", got, want)
	}
}

// TestFlatHeaderReservedRoundTrip 验证保留区原样搬运。
func TestFlatHeaderReservedRoundTrip(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)

	reserved := []byte{0xde, 0xad, 0xbe, 0xef, 0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08}
	raw, err := c.EncodeHeader(session.Header{Cmd: 1, ReqID: 2, Reserved: reserved}, nil)
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := c.DecodeHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(h.Reserved, reserved) {
		t.Fatalf("保留区未原样搬运：got % x", h.Reserved)
	}
}

// TestFlatHeaderReplyKeepsReserved 验证应答头保留源地址信息。
func TestFlatHeaderReplyKeepsReserved(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)

	reserved := bytes.Repeat([]byte{0xAB}, 12)
	reply := c.ReplyHeader(session.Header{Cmd: 0x11, ReqID: 5, Reserved: reserved})

	if !bytes.Equal(reply.Reserved, reserved) {
		t.Fatal("应答应保留原始保留区，由业务 codec 决定是否交换")
	}
	if reply.Cmd != 0x91 || !reply.IsResp {
		t.Fatalf("应答头不符: %+v", reply)
	}
}

// TestReplyWithCodeCompat 验证旧签名适配器。
func TestReplyWithCodeCompat(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	req := session.Envelope{
		Cmd: 0x11, ReqID: 3,
		Reserved: bytes.Repeat([]byte{0}, 12),
	}
	reply := session.ReplyWithCode(p, req, []byte("ok"), 7)

	if reply.Cmd != 0x91 {
		t.Fatalf("应答命令号不符: 0x%02X", reply.Cmd)
	}
	// code 应写入保留区末尾 4 字节
	if got := reply.Reserved[len(reply.Reserved)-4:]; got[3] != 7 {
		t.Fatalf("code 未写入保留区: % x", got)
	}
}
