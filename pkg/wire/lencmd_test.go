package wire_test

import (
	"bytes"
	"errors"
	"io"
	"testing"

	"github.com/lucas-sw/prism/pkg/wire"
)

// 固定字节向量：这些断言锁定线上格式，改布局必须先改这里。
func TestLenCmdCodecVectors(t *testing.T) {
	// cmd16：[2B BE len][1B cmd][payload]
	c16 := wire.LenCmdCodec{LenBytes: 2, CmdBytes: 1, BigEndian: true}

	want := []byte{0x00, 0x04, 0x81, 'o', 'k', 0x00}
	var buf bytes.Buffer
	if err := c16.WriteFrame(&buf, wire.Frame{Cmd: 0x81, Payload: []byte{'o', 'k', 0x00}}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), want) {
		t.Fatalf("cmd16 编码\n got: % X\nwant: % X", buf.Bytes(), want)
	}

	got, err := c16.ReadFrame(bytes.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	if got.Cmd != 0x81 || got.Seq != "" || !bytes.Equal(got.Payload, []byte{'o', 'k', 0x00}) {
		t.Fatalf("cmd16 解码: %+v", got)
	}

	// cmd32：[4B BE len][2B cmd][4B seq][payload]
	c32 := wire.LenCmdCodec{LenBytes: 4, CmdBytes: 2, SeqBytes: 4, BigEndian: true}
	want32 := []byte{0x00, 0x00, 0x00, 0x08, 0x01, 0x22, 0x00, 0x00, 0x00, 0x07, 'h', 'i'}
	buf.Reset()
	if err := c32.WriteFrame(&buf, wire.Frame{Cmd: 0x0122, Seq: "7", Payload: []byte("hi")}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(buf.Bytes(), want32) {
		t.Fatalf("cmd32 编码\n got: % X\nwant: % X", buf.Bytes(), want32)
	}
	got, err = c32.ReadFrame(bytes.NewReader(want32))
	if err != nil {
		t.Fatal(err)
	}
	if got.Cmd != 0x0122 || got.Seq != "7" || string(got.Payload) != "hi" {
		t.Fatalf("cmd32 解码: %+v", got)
	}
}

// 一轮一帧：TCP 流里连续多帧必须逐帧读出，不粘连、不丢字节。
func TestLenCmdCodecStream(t *testing.T) {
	c := wire.LenCmdCodec{LenBytes: 2, CmdBytes: 1, BigEndian: true}
	var buf bytes.Buffer
	for i := 0; i < 3; i++ {
		_ = c.WriteFrame(&buf, wire.Frame{Cmd: uint32(0x10 + i), Payload: []byte{byte(i)}})
	}
	r := bytes.NewReader(buf.Bytes())
	for i := 0; i < 3; i++ {
		f, err := c.ReadFrame(r)
		if err != nil {
			t.Fatalf("第 %d 帧: %v", i+1, err)
		}
		if f.Cmd != uint32(0x10+i) || len(f.Payload) != 1 || f.Payload[0] != byte(i) {
			t.Fatalf("第 %d 帧内容错: %+v", i+1, f)
		}
	}
	if r.Len() != 0 {
		t.Fatalf("剩余 %d 字节未消费", r.Len())
	}
}

// 非法输入必须报错，不能静默产出半帧。
func TestLenCmdCodecErrors(t *testing.T) {
	c := wire.LenCmdCodec{LenBytes: 2, CmdBytes: 1, BigEndian: true}

	if _, err := c.ReadFrame(bytes.NewReader([]byte{0x00})); err == nil {
		t.Fatal("长度字段不足应报错")
	}
	// 长度声明 8 字节但只有 2 字节 body：半包必须报错而不是返回短载荷。
	if _, err := c.ReadFrame(bytes.NewReader([]byte{0x00, 0x08, 0x01, 0x02})); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("半包应报 io.ErrUnexpectedEOF，实际: %v", err)
	}
	if _, err := c.ReadFrame(bytes.NewReader([]byte{0x00, 0x00})); err == nil {
		t.Fatal("长度 0 应报错")
	}
	var buf bytes.Buffer
	if err := c.WriteFrame(&buf, wire.Frame{Cmd: 0x100}); err == nil {
		t.Fatal("命令号超 1 字节应报错")
	}
	if err := c.WriteFrame(&buf, wire.Frame{Cmd: 0x01, Seq: "x"}); err == nil {
		t.Fatal("无关联号槽位却给了 seq，应报错")
	}
}
