package session_test

// 本文件验证正交分层：HeaderCodec 与 MessageCodec 可独立替换、自由组合。

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"github.com/lucas-sw/prism/pkg/session"
)

// ---- 测试替身 ----

// fakeMsg 是不依赖 protobuf 的业务消息。
type fakeMsg struct{ Text string }

// fakeMessageCodec 按 cmd 在 fakeMsg 与字节间转换，模拟生成器产出的 switch。
type fakeMessageCodec struct{}

func (fakeMessageCodec) DecodeMessage(cmd uint32, payload []byte) (any, error) {
	if cmd != 0x10 && cmd != 0x90 {
		return nil, errors.New("unknown cmd")
	}
	return fakeMsg{Text: string(payload)}, nil
}

func (fakeMessageCodec) EncodeMessage(_ uint32, msg any) ([]byte, error) {
	m, ok := msg.(fakeMsg)
	if !ok {
		return nil, errors.New("unexpected message type")
	}
	return []byte(m.Text), nil
}

// crcHeaderCodec 演示另一种头格式：带 2 字节魔数 + 2 字节 CRC 占位。
type crcHeaderCodec struct{ session.FlatHeaderCodec }

func (c crcHeaderCodec) DecodeHeader(frame []byte) (session.Header, []byte, error) {
	if len(frame) < 4 {
		return session.Header{}, nil, errors.New("crc frame too short")
	}
	// 跳过 2 字节魔数 + 2 字节 CRC，其余交给定长头实现。
	return c.FlatHeaderCodec.DecodeHeader(frame[4:])
}

func (c crcHeaderCodec) EncodeHeader(h session.Header, payload []byte) ([]byte, error) {
	body, err := c.FlatHeaderCodec.EncodeHeader(h, payload)
	if err != nil {
		return nil, err
	}
	out := make([]byte, 4+len(body))
	binary.BigEndian.PutUint16(out[0:2], 0xBEEF) // 魔数
	copy(out[4:], body)
	return out, nil
}

// ---- HeaderCodec 测试 ----

// TestFlatHeaderCodecRoundTrip 验证定长头的编解码往返。
func TestFlatHeaderCodecRoundTrip(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)
	h := session.Header{Cmd: 0x11, ReqID: 7, SrcTermID: 100, DstTermID: 200}

	raw, err := c.EncodeHeader(h, []byte("hi"))
	if err != nil {
		t.Fatal(err)
	}
	got, payload, err := c.DecodeHeader(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got != h {
		t.Fatalf("头不一致: %+v != %+v", got, h)
	}
	if string(payload) != "hi" {
		t.Fatalf("载荷不一致: %q", payload)
	}
}

// TestFlatHeaderCodecShort 验证短帧报错格式。
func TestFlatHeaderCodecShort(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)
	_, _, err := c.DecodeHeader([]byte{1, 2})
	if err == nil {
		t.Fatal("短帧应报错")
	}
	assertErrFormat(t, err, "[prism/session:header]")
}

// TestReplyHeader 验证应答头的命令号与终端交换。
func TestReplyHeader(t *testing.T) {
	c := session.NewFlatHeaderCodec(0x80)
	req := session.Header{Cmd: 0x11, ReqID: 9, SrcTermID: 100, DstTermID: 200}

	reply := c.ReplyHeader(req, 0)
	if reply.Cmd != 0x91 {
		t.Fatalf("应答命令号应为 0x91，得到 0x%02X", reply.Cmd)
	}
	if !reply.IsResp {
		t.Fatal("应答必须标记 IsResp")
	}
	if reply.SrcTermID != 200 || reply.DstTermID != 100 {
		t.Fatalf("终端 ID 应互换: %+v", reply)
	}
}

// TestValidateHeaderCodecNil 验证 nil 头编解码器报错。
func TestValidateHeaderCodecNil(t *testing.T) {
	err := session.ValidateHeaderCodec(nil)
	if err == nil {
		t.Fatal("nil 应报错")
	}
	assertErrFormat(t, err, "[prism/session:init]")
}

// ---- 正交组合测试 ----

// TestPipelineDecodesMessage 验证配置 MessageCodec 时载荷被解成消息。
func TestPipelineDecodesMessage(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), fakeMessageCodec{})

	raw, err := p.Encode(session.Envelope{
		Cmd: 0x10, ReqID: 3,
		Body: session.EnvelopeBody{Msg: fakeMsg{Text: "hello"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	env, err := p.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if env.Body.Msg == nil {
		t.Fatal("应解出消息")
	}
	if m, ok := env.Body.Msg.(fakeMsg); !ok || m.Text != "hello" {
		t.Fatalf("消息内容不符: %+v", env.Body.Msg)
	}
}

// TestPipelineWithoutMessageCodec 验证不配 MessageCodec 时载荷保持原始字节。
func TestPipelineWithoutMessageCodec(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)

	raw, err := p.Encode(session.Envelope{
		Cmd: 0x10, Body: session.EnvelopeBody{Raw: []byte("raw")},
	})
	if err != nil {
		t.Fatal(err)
	}
	env, err := p.Decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	if string(env.Body.Raw) != "raw" {
		t.Fatalf("应保留原始字节，得到 %q", env.Body.Raw)
	}
	if env.Body.Msg != nil {
		t.Fatal("未配置 MessageCodec 时不应解出消息")
	}
}

// TestPipelineMsgWithoutCodec 验证有消息但无 MessageCodec 时报错而非静默。
func TestPipelineMsgWithoutCodec(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)
	_, err := p.Encode(session.Envelope{Cmd: 0x10, Body: session.EnvelopeBody{Msg: fakeMsg{Text: "x"}}})
	if err == nil {
		t.Fatal("应报错")
	}
	assertErrFormat(t, err, "[prism/session:encode]")
}

// TestPipelineSwappableHeader 验证换掉 HeaderCodec（加 CRC）而 MessageCodec 不变。
func TestPipelineSwappableHeader(t *testing.T) {
	message := fakeMessageCodec{}

	flat := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), message)
	crc := session.NewEnvelopePipeline(crcHeaderCodec{FlatHeaderCodec: session.NewFlatHeaderCodec(0x80)}, message)

	env := session.Envelope{Cmd: 0x10, ReqID: 5, Body: session.EnvelopeBody{Msg: fakeMsg{Text: "x"}}}

	flatRaw, err := flat.Encode(env)
	if err != nil {
		t.Fatal(err)
	}
	crcRaw, err := crc.Encode(env)
	if err != nil {
		t.Fatal(err)
	}
	if len(crcRaw) != len(flatRaw)+4 {
		t.Fatalf("CRC 头应比定长头多 4 字节：%d vs %d", len(crcRaw), len(flatRaw))
	}

	// 两种头各自解回同样的消息
	for name, p := range map[string]*session.EnvelopePipeline{"flat": flat, "crc": crc} {
		raw := flatRaw
		if name == "crc" {
			raw = crcRaw
		}
		got, err := p.Decode(raw)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		m, ok := got.Body.Msg.(fakeMsg)
		if !ok || m.Text != "x" {
			t.Fatalf("%s: 消息不符 %+v", name, got.Body.Msg)
		}
	}
}

// TestPipelineBuildReply 验证应答构造走 HeaderCodec 的规则。
func TestPipelineBuildReply(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), nil)
	req := session.Envelope{Cmd: 0x11, ReqID: 3, SrcTermID: 1, DstTermID: 2}

	reply := p.BuildReply(req, []byte("ok"), 0)
	if reply.Cmd != 0x91 || !reply.IsResp {
		t.Fatalf("应答不符: %+v", reply)
	}
	if reply.SrcTermID != 2 || reply.DstTermID != 1 {
		t.Fatalf("终端 ID 应互换: %+v", reply)
	}
}

// TestPipelineDecodeUnknownCmd 验证未知命令的报错格式。
func TestPipelineDecodeUnknownCmd(t *testing.T) {
	p := session.NewEnvelopePipeline(session.NewFlatHeaderCodec(0x80), fakeMessageCodec{})
	raw, err := p.Encode(session.Envelope{Cmd: 0x77, Body: session.EnvelopeBody{Raw: []byte("x")}})
	if err != nil {
		t.Fatal(err)
	}
	_, err = p.Decode(raw)
	if err == nil {
		t.Fatal("未知命令应报错")
	}
	assertErrFormat(t, err, "[prism/session:decode]")
}

// assertErrFormat 校验错误统一格式：[prism/<layer>:<reason>] ... -> Hint: ...
func assertErrFormat(t *testing.T, err error, prefix string) {
	t.Helper()
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		t.Errorf("错误应以 %q 开头，得到 %q", prefix, msg)
	}
	if !strings.Contains(msg, "-> Hint:") {
		t.Errorf("错误应包含 Hint，得到 %q", msg)
	}
}
