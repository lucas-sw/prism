package session

// ScanVarintField 在不反序列化消息的前提下，从 protobuf 载荷中提取某个 varint 字段。
//
// 这是 L3 的「轻量化 seq 提取」：只做 wire tag 扫描，绝不构造业务消息。
func ScanVarintField(payload []byte, fieldNum int) (uint64, bool) {
	b := payload
	for len(b) > 0 {
		tag, n := readVarint(b)
		if n <= 0 {
			return 0, false
		}
		b = b[n:]
		fn := int(tag >> 3)
		wt := tag & 0x7

		switch wt {
		case 0: // varint
			v, m := readVarint(b)
			if m <= 0 {
				return 0, false
			}
			if fn == fieldNum {
				return v, true
			}
			b = b[m:]
		case 1: // fixed64
			if len(b) < 8 {
				return 0, false
			}
			b = b[8:]
		case 2: // length-delimited
			l, m := readVarint(b)
			if m <= 0 || uint64(len(b)-m) < l {
				return 0, false
			}
			b = b[m+int(l):]
		case 5: // fixed32
			if len(b) < 4 {
				return 0, false
			}
			b = b[4:]
		default:
			return 0, false
		}
	}
	return 0, false
}

func readVarint(b []byte) (uint64, int) {
	var x uint64
	var s uint
	for i, c := range b {
		if i == 10 {
			return 0, -1
		}
		if c < 0x80 {
			return x | uint64(c)<<s, i + 1
		}
		x |= uint64(c&0x7f) << s
		s += 7
	}
	return 0, 0
}
