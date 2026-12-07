package session_test

// 本文件是可运行的用法文档：演示如何为同一套 L2 底座插拔不同的信封协议。
//
// 运行：go test ./pkg/session -run TestUsage -v

import (
	"fmt"
	"testing"

	"github.com/lucas-sw/prism/pkg/session"
)

// opssPacket 模拟某业务协议的 Packet 信封（真实项目里由 proto 生成）。
type opssPacket struct {
	Cmd       uint32
	RequestID uint32
	SrcTermID uint32
	DstTermID uint32
	Code      int32
	Payload   []byte
}

// opssCodec 是手写实现的 EnvelopeCodec，演示自定义信封如何接入。
//
// 与生成版（envelope_gen.go）语义一致，但这里手工序列化，便于关注适配层本身。
type opssCodec struct{ respMask uint32 }

func (c opssCodec) Decode(frame []byte) (session.Envelope, error) {
	if len(frame) < 20 {
		return session.Envelope{}, fmt.Errorf(
			"[prism/session:decode] short opss frame: %d -> Hint: check frame version", len(frame))
	}
	p := opssPacket{
		Cmd:       le32(frame[0:]),
		RequestID: le32(frame[4:]),
		SrcTermID: le32(frame[8:]),
		DstTermID: le32(frame[12:]),
		Code:      int32(le32(frame[16:])),
		Payload:   frame[20:],
	}
	return session.Envelope{
		Cmd:       p.Cmd,
		ReqID:     p.RequestID,
		IsResp:    p.Cmd&c.respMask != 0,
		SrcTermID: p.SrcTermID,
		DstTermID: p.DstTermID,
		Code:      p.Code,
		Body:      session.EnvelopeBody{Raw: p.Payload},
		Raw:       p,
	}, nil
}

func (c opssCodec) Encode(env session.Envelope) ([]byte, error) {
	out := make([]byte, 20, 20+len(env.Body.Raw))
	putLE32(out[0:], env.Cmd)
	putLE32(out[4:], env.ReqID)
	putLE32(out[8:], env.SrcTermID)
	putLE32(out[12:], env.DstTermID)
	putLE32(out[16:], uint32(env.Code))
	return append(out, env.Body.Raw...), nil
}

func (c opssCodec) BuildReply(req session.Envelope, payload []byte, code int32) session.Envelope {
	return session.Envelope{
		Cmd:       req.Cmd | c.respMask,
		ReqID:     req.ReqID,
		IsResp:    true,
		SrcTermID: req.DstTermID,
		DstTermID: req.SrcTermID,
		Code:      code,
		Body:      session.EnvelopeBody{Raw: payload},
	}
}

func le32(b []byte) uint32 {
	return uint32(b[0]) | uint32(b[1])<<8 | uint32(b[2])<<16 | uint32(b[3])<<24
}

func putLE32(b []byte, v uint32) {
	b[0], b[1], b[2], b[3] = byte(v), byte(v>>8), byte(v>>16), byte(v>>24)
}

// TestUsageSameBaseTwoCodecs 演示同一套底座可插拔两种信封协议。
func TestUsageSameBaseTwoCodecs(t *testing.T) {
	// 两种实现都满足同一个接口，装配层按配置二选一。
	codecs := map[string]session.EnvelopeCodec{
		"default": session.NewDefaultHeaderCodec(0x80),
		"opss":    opssCodec{respMask: 0x80},
	}

	for name, codec := range codecs {
		t.Run(name, func(t *testing.T) {
			// 1) 请求帧往返
			req := session.Envelope{
				Cmd: 0x11, ReqID: 7, SrcTermID: 100, DstTermID: 200,
				Body: session.EnvelopeBody{Raw: []byte("login")},
			}
			raw, err := codec.Encode(req)
			if err != nil {
				t.Fatalf("Encode 失败: %v", err)
			}
			got, err := codec.Decode(raw)
			if err != nil {
				t.Fatalf("Decode 失败: %v", err)
			}
			if got.Cmd != req.Cmd || got.ReqID != req.ReqID {
				t.Fatalf("命令号/关联号不一致: %+v", got)
			}
			if got.IsResp {
				t.Fatal("请求不应标记为响应")
			}

			// 2) 回包：命令号、方向、终端交换由 codec 自己决定
			reply := codec.BuildReply(got, []byte("ok"), 0)
			if reply.Cmd != 0x91 {
				t.Fatalf("应答命令号应为 0x91，得到 0x%02X", reply.Cmd)
			}
			if !reply.IsResp || reply.ReqID != req.ReqID {
				t.Fatalf("应答关联信息不符: %+v", reply)
			}
			if reply.SrcTermID != 200 || reply.DstTermID != 100 {
				t.Fatalf("Src/Dst 应互换: %+v", reply)
			}

			// 3) 应答帧同样可往返
			rawReply, err := codec.Encode(reply)
			if err != nil {
				t.Fatalf("应答 Encode 失败: %v", err)
			}
			back, err := codec.Decode(rawReply)
			if err != nil {
				t.Fatalf("应答 Decode 失败: %v", err)
			}
			if !back.IsResp || back.Code != 0 {
				t.Fatalf("应答往返不符: %+v", back)
			}
		})
	}
}

// TestUsageCustomCodecError 演示自定义 codec 的错误也遵循统一格式。
func TestUsageCustomCodecError(t *testing.T) {
	codec := opssCodec{respMask: 0x80}
	_, err := codec.Decode([]byte{1, 2})
	if err == nil {
		t.Fatal("短帧应报错")
	}
	t.Logf("自定义 codec 的报错: %v", err)
}
