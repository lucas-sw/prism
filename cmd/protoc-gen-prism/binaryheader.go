package main

import (
	"fmt"
	"strings"
)

// 本文件校验 [envelope.binary_header]：非 protobuf 的二进制头描述。
//
// 适用协议形如：
//
//	struct frame {
//	    uint16 magic;   uint32 cmd;   uint32 seq;
//	    uint16 crc;     uint8  payload[];
//	};
//
// 字段按声明顺序紧凑排列，宽度由 type 决定；校验类字段不进入 Session.Header。

// 二进制头字段的逻辑含义。
const (
	bhMagic    = "magic"
	bhCmd      = "cmd"
	bhReqID    = "req_id"
	bhIsResp   = "is_resp"
	bhSrcTerm  = "src_term_id"
	bhDstTerm  = "dst_term_id"
	bhCode     = "code"
	bhLength   = "length"
	bhCRC      = "crc"
	bhReserved = "reserved"
)

// 二进制头字段的宽度类型。
const (
	btU8    = "u8"
	btU16   = "u16"
	btU32   = "u32"
	btU64   = "u64"
	btI32   = "i32"
	btBytes = "bytes"
)

// 校验算法。
const (
	crc16Modbus = "crc16-modbus"
	crc16CCITT  = "crc16-ccitt"
	crc32IEEE   = "crc32-ieee"
	sum8        = "sum8"
)

// 字节序。
const (
	endianBE = "be"
	endianLE = "le"
)

// knownBinaryFields 是 field 的合法取值。
var knownBinaryFields = []string{
	bhMagic, bhCmd, bhReqID, bhIsResp, bhSrcTerm, bhDstTerm,
	bhCode, bhLength, bhCRC, bhReserved,
}

// validateBinaryHeader 校验二进制头描述并返回规范化配置。
func validateBinaryHeader(ec envelopeConfig) (envelopeConfig, error) {
	if len(ec.BinaryHeader) == 0 {
		return ec, nil
	}

	// 二进制头模式下 message 无意义：头不再由 protobuf 消息承载。
	if ec.Message != "" {
		return ec, fmt.Errorf(
			"[gen:envelope] 同时设置了 message = %q 与 [[envelope.binary_header]] -> Hint: 二进制头不使用 protobuf 消息，删掉 message", ec.Message)
	}
	// 字段映射同样只对 protobuf 头有意义。
	if hasAnyEnvelopeField(ec.Fields) {
		return ec, fmt.Errorf(
			"[gen:envelope] 二进制头模式不应设置 [envelope.fields] -> Hint: 用 [[envelope.binary_header]] 描述每个字段")
	}

	switch ec.Endian {
	case "", endianBE:
		ec.Endian = endianBE
	case endianLE:
		ec.Endian = endianLE
	default:
		return ec, fmt.Errorf(
			"[gen:envelope] endian = %q 无效 -> Hint: 取值 be（大端，默认）或 le（小端）", ec.Endian)
	}

	seen := map[string]bool{}
	for i := range ec.BinaryHeader {
		f := &ec.BinaryHeader[i]
		if err := validateBinaryField(f, i); err != nil {
			return ec, err
		}
		if f.Field == bhReserved {
			continue // reserved 可重复
		}
		if seen[f.Field] {
			return ec, fmt.Errorf(
				"[gen:envelope] [[envelope.binary_header]] 中 field = %q 重复声明 -> Hint: 每个逻辑字段只能出现一次", f.Field)
		}
		seen[f.Field] = true
	}

	// 必备字段：cmd 必须有（路由依赖它）。
	if !seen[bhCmd] {
		return ec, fmt.Errorf(
			"[gen:envelope] [[envelope.binary_header]] 缺少 field = \"cmd\" -> Hint: 路由必须知道命令号在头的哪个位置")
	}
	return ec, nil
}

// validateBinaryField 校验单个二进制头字段。
func validateBinaryField(f *binaryHeaderField, idx int) error {
	if f.Field == "" {
		return fmt.Errorf(
			"[gen:envelope] [[envelope.binary_header]] 第 %d 项缺少 field -> Hint: 取值 %s",
			idx+1, strings.Join(knownBinaryFields, "|"))
	}
	if !containsStr(knownBinaryFields, f.Field) {
		return fmt.Errorf(
			"[gen:envelope] [[envelope.binary_header]] 第 %d 项 field = %q 无效 -> Hint: 取值 %s",
			idx+1, f.Field, strings.Join(knownBinaryFields, "|"))
	}

	switch f.Type {
	case btU8, btU16, btU32, btU64, btI32:
	case btBytes:
		if f.Size <= 0 {
			return fmt.Errorf(
				"[gen:envelope] [[envelope.binary_header]] field = %q type = \"bytes\" 必须给出 size -> Hint: size = <字节数>", f.Field)
		}
	case "":
		return fmt.Errorf(
			"[gen:envelope] [[envelope.binary_header]] field = %q 缺少 type -> Hint: 取值 u8|u16|u32|u64|i32|bytes", f.Field)
	default:
		return fmt.Errorf(
			"[gen:envelope] [[envelope.binary_header]] field = %q type = %q 无效 -> Hint: 取值 u8|u16|u32|u64|i32|bytes",
			f.Field, f.Type)
	}

	// 校验字段必须声明算法。
	if f.Field == bhCRC {
		switch f.Algorithm {
		case "", crc16Modbus, crc16CCITT, crc32IEEE, sum8:
		default:
			return fmt.Errorf(
				"[gen:envelope] crc 算法 %q 不支持 -> Hint: 取值 crc16-modbus|crc16-ccitt|crc32-ieee|sum8", f.Algorithm)
		}
		if f.Algorithm == "" {
			f.Algorithm = crc16Modbus
		}
		switch f.Covers {
		case "", "full", "payload":
		default:
			return fmt.Errorf(
				"[gen:envelope] crc covers = %q 无效 -> Hint: 取值 full（默认，含头）或 payload", f.Covers)
		}
		if f.Covers == "" {
			f.Covers = "full"
		}
		// 宽度与算法对齐
		want := 2
		if f.Algorithm == crc32IEEE {
			want = 4
		}
		if f.Algorithm == sum8 {
			want = 1
		}
		got := typeWidth(f.Type)
		if got != want {
			return fmt.Errorf(
				"[gen:envelope] crc 算法 %s 需要 %d 字节，但 type = %q（%d 字节）-> Hint: 改用匹配的 type",
				f.Algorithm, want, f.Type, got)
		}
	}

	// magic / reserved 的取值上限由宽度决定
	if f.Field == bhMagic || f.Field == bhReserved {
		w := typeWidth(f.Type)
		if w > 0 && w < 8 && f.Value >= uint64(1)<<(uint(w)*8) {
			return fmt.Errorf(
				"[gen:envelope] field = %q 的 value = %#x 超出 %s 范围 -> Hint: 检查 type 或改用更宽的字段",
				f.Field, f.Value, f.Type)
		}
	}
	return nil
}

// typeWidth 返回类型的字节宽度；bytes 返回 0（由 size 决定）。
func typeWidth(t string) int {
	switch t {
	case btU8:
		return 1
	case btU16:
		return 2
	case btU32, btI32:
		return 4
	case btU64:
		return 8
	}
	return 0
}

// containsStr 判断切片是否包含指定字符串。
func containsStr(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
