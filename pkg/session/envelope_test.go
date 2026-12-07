package session_test

import (
	"strings"
	"testing"

	"github.com/lucas-sw/prism/pkg/session"
)

// TestDefaultHeaderCodecRoundTrip 验证默认信封编解码往返一致。
func TestDefaultHeaderCodecRoundTrip(t *testing.T) {
	c := session.NewDefaultHeaderCodec(0x80)

	in := session.Envelope{
		Cmd:       0x11,
		ReqID:     7,
		SrcTermID: 100,
		DstTermID: 200,
		Body:      session.EnvelopeBody{Raw: []byte("hello")},
	}
	raw, err := c.Encode(in)
	if err != nil {
		t.Fatal(err)
	}

	out, err := c.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if out.Cmd != in.Cmd || out.ReqID != in.ReqID {
		t.Fatalf("cmd/reqID 不一致: %+v", out)
	}
	if out.SrcTermID != in.SrcTermID || out.DstTermID != in.DstTermID {
		t.Fatalf("termID 不一致: %+v", out)
	}
	if string(out.Body.Raw) != "hello" {
		t.Fatalf("payload 不一致: %q", out.Body.Raw)
	}
	if out.IsResp {
		t.Fatal("请求不应被标记为响应")
	}
}

// TestDefaultHeaderCodecBuildReply 验证应答信封的命令号、方向与终端交换。
func TestDefaultHeaderCodecBuildReply(t *testing.T) {
	c := session.NewDefaultHeaderCodec(0x80)

	req := session.Envelope{
		Cmd: 0x11, ReqID: 9, SrcTermID: 100, DstTermID: 200,
	}
	reply := c.BuildReply(req, []byte("ans"), 0)

	if reply.Cmd != 0x91 {
		t.Fatalf("应答命令号应为 req|0x80 = 0x91，得到 0x%02X", reply.Cmd)
	}
	if !reply.IsResp {
		t.Fatal("应答必须标记 IsResp")
	}
	if reply.ReqID != 9 {
		t.Fatalf("ReqID 应沿用请求值，得到 %d", reply.ReqID)
	}
	if reply.SrcTermID != 200 || reply.DstTermID != 100 {
		t.Fatalf("Src/Dst 应互换，得到 %d -> %d", reply.SrcTermID, reply.DstTermID)
	}
	if reply.Code != 0 {
		t.Fatalf("code 应为 0，得到 %d", reply.Code)
	}
}

// TestDefaultHeaderCodecShortFrame 验证短帧的报错格式。
func TestDefaultHeaderCodecShortFrame(t *testing.T) {
	c := session.NewDefaultHeaderCodec(0x80)

	_, err := c.Decode([]byte{0x01, 0x02})
	if err == nil {
		t.Fatal("短帧应报错")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "[prism/session:decode]") {
		t.Fatalf("错误应以 [prism/session:decode] 开头，得到 %q", msg)
	}
	if !strings.Contains(msg, "-> Hint:") {
		t.Fatalf("错误应包含 Hint，得到 %q", msg)
	}
}

// TestValidateEnvelopeCodecNil 验证 nil codec 的报错格式。
func TestValidateEnvelopeCodecNil(t *testing.T) {
	err := session.ValidateEnvelopeCodec(nil)
	if err == nil {
		t.Fatal("nil codec 应报错")
	}
	msg := err.Error()
	if !strings.HasPrefix(msg, "[prism/session:init]") {
		t.Fatalf("错误应以 [prism/session:init] 开头，得到 %q", msg)
	}
	if !strings.Contains(msg, "EnvelopeCodec is nil") || !strings.Contains(msg, "-> Hint:") {
		t.Fatalf("错误缺少关键内容: %q", msg)
	}
}

// TestValidateEnvelopeCodecOK 验证非 nil codec 通过。
func TestValidateEnvelopeCodecOK(t *testing.T) {
	c := session.NewDefaultHeaderCodec(0x80)
	if err := session.ValidateEnvelopeCodec(c); err != nil {
		t.Fatalf("有效 codec 不应报错: %v", err)
	}
}

// TestEnvelopeCodecInterface 验证自定义 codec 可满足接口（可插拔性）。
func TestEnvelopeCodecInterface(t *testing.T) {
	var _ session.EnvelopeCodec = session.NewDefaultHeaderCodec(0x80)
	var _ session.EnvelopeCodec = fakePacketCodec{}
}

// fakePacketCodec 模拟一个自定义协议信封，用于验证可插拔性。
type fakePacketCodec struct{}

func (fakePacketCodec) Decode(frame []byte) (session.Envelope, error) {
	if len(frame) == 0 {
		return session.Envelope{}, errShortFrame
	}
	return session.Envelope{
		Cmd:    uint32(frame[0]),
		IsResp: len(frame) > 1 && frame[1] == 1,
		Body:   session.EnvelopeBody{Raw: frame[2:]},
	}, nil
}

func (fakePacketCodec) Encode(env session.Envelope) ([]byte, error) {
	out := make([]byte, 2, 2+len(env.Body.Raw))
	out[0] = byte(env.Cmd)
	if env.IsResp {
		out[1] = 1
	}
	return append(out, env.Body.Raw...), nil
}

func (fakePacketCodec) BuildReply(req session.Envelope, payload []byte, code int32) session.Envelope {
	return session.Envelope{Cmd: req.Cmd + 1, IsResp: true, Code: code, Body: session.EnvelopeBody{Raw: payload}}
}

var errShortFrame = errStr("short frame")

type errStr string

func (e errStr) Error() string { return string(e) }

// TestFakeCodecUsable 验证自定义 codec 经接口调用可正常往返。
func TestFakeCodecUsable(t *testing.T) {
	var c session.EnvelopeCodec = fakePacketCodec{}

	raw, err := c.Encode(session.Envelope{Cmd: 0x11, Body: session.EnvelopeBody{Raw: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	env, err := c.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if env.Cmd != 0x11 || string(env.Body.Raw) != "x" {
		t.Fatalf("往返失败: %+v", env)
	}

	reply := c.BuildReply(env, nil, 0)
	if reply.Cmd != 0x12 || !reply.IsResp {
		t.Fatalf("BuildReply 结果不符: %+v", reply)
	}
}
