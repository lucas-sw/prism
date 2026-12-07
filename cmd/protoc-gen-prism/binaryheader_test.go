package main

import (
	"strings"
	"testing"
)

// crcHeader 返回一份带魔数与 CRC 的二进制头配置。
func crcHeader() envelopeConfig {
	return envelopeConfig{
		Endian:      endianBE,
		RespCmdMask: 0x80,
		BinaryHeader: []binaryHeaderField{
			{Field: "magic", Type: "u16", Value: 0xBEEF},
			{Field: "cmd", Type: "u16"},
			{Field: "req_id", Type: "u32"},
			{Field: "src_term_id", Type: "u32"},
			{Field: "dst_term_id", Type: "u32"},
			{Field: "code", Type: "i32"},
			{Field: "crc", Type: "u16", Algorithm: "crc16-modbus", Covers: "payload"},
		},
	}
}

// TestValidateBinaryHeaderOK 验证合法二进制头配置通过。
func TestValidateBinaryHeaderOK(t *testing.T) {
	got, err := validateBinaryHeader(crcHeader())
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if got.Endian != endianBE {
		t.Fatalf("未指定 endian 时应默认 be，得到 %q", got.Endian)
	}
	if binaryHeaderLen(got) != 22 {
		t.Fatalf("头长应为 22，得到 %d", binaryHeaderLen(got))
	}
}

// TestValidateBinaryHeaderEmpty 验证未配置时直接放行。
func TestValidateBinaryHeaderEmpty(t *testing.T) {
	if _, err := validateBinaryHeader(envelopeConfig{}); err != nil {
		t.Fatalf("未配置不应报错: %v", err)
	}
}

// TestValidateBinaryHeaderMissingCmd 验证缺少 cmd 时报错。
func TestValidateBinaryHeaderMissingCmd(t *testing.T) {
	ec := crcHeader()
	ec.BinaryHeader = ec.BinaryHeader[1:] // 去掉 magic
	ec.BinaryHeader[0] = binaryHeaderField{Field: "req_id", Type: "u32"}
	ec.BinaryHeader = append(ec.BinaryHeader[:0:0], ec.BinaryHeader[1:]...)

	_, err := validateBinaryHeader(ec)
	if err == nil {
		t.Fatal("缺少 cmd 应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "缺少")
}

// TestValidateBinaryHeaderConflict 验证同时设置 message 与 binary_header 报错。
func TestValidateBinaryHeaderConflict(t *testing.T) {
	ec := crcHeader()
	ec.Message = "Packet"

	_, err := validateBinaryHeader(ec)
	if err == nil {
		t.Fatal("同时设置 message 与 binary_header 应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "二进制头不使用 protobuf 消息")
}

// TestValidateBinaryHeaderBadType 验证非法 type 报错。
func TestValidateBinaryHeaderBadType(t *testing.T) {
	ec := crcHeader()
	ec.BinaryHeader[1].Type = "u128"

	_, err := validateBinaryHeader(ec)
	if err == nil {
		t.Fatal("非法 type 应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "无效")
}

// TestValidateBinaryHeaderCRCMismatch 验证 CRC 宽度与算法不符时报告。
func TestValidateBinaryHeaderCRCMismatch(t *testing.T) {
	ec := crcHeader()
	for i := range ec.BinaryHeader {
		if ec.BinaryHeader[i].Field == "crc" {
			ec.BinaryHeader[i].Algorithm = crc32IEEE // 需要 4 字节
		}
	}

	_, err := validateBinaryHeader(ec)
	if err == nil {
		t.Fatal("CRC 宽度不符应报错")
	}
	assertFormat(t, err, "[gen:envelope]", "需要 4 字节")
}

// TestBinaryHeaderLenWithBytes 验证 bytes 类型按 size 计算宽度。
func TestBinaryHeaderLenWithBytes(t *testing.T) {
	ec := envelopeConfig{
		BinaryHeader: []binaryHeaderField{
			{Field: "magic", Type: "u16", Value: 0xBEEF},
			{Field: "cmd", Type: "u32"},
			{Field: "reserved", Type: "bytes", Size: 8},
		},
	}
	if got := binaryHeaderLen(ec); got != 14 {
		t.Fatalf("头长应为 2+4+8=14，得到 %d", got)
	}
}

// TestRenderBinaryHeaderGenCompiles 验证生成的代码结构完整。
func TestRenderBinaryHeaderGenCompiles(t *testing.T) {
	p := &Protocol{Envelope: crcHeader()}
	src := renderBinaryHeaderGen(p, "devserver")

	for _, want := range []string{
		"package devserver",
		"type BinaryHeaderCodec struct{}",
		"func (BinaryHeaderCodec) DecodeHeader(",
		"func (BinaryHeaderCodec) EncodeHeader(",
		"func (BinaryHeaderCodec) ReplyHeader(",
		"crc16Modbus",
		"offMagic",
		"envelopeConfigured = true",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("生成代码缺少 %q", want)
		}
	}
	// 不应出现 protobuf 的 import 依赖（注释里的说明文字不算）
	if strings.Contains(src, "protobuf/proto") || strings.Contains(src, "google.golang.org") {
		t.Error("二进制头不应 import protobuf")
	}
}
