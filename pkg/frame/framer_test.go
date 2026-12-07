package frame_test

import (
	"encoding/binary"
	"testing"

	"github.com/lucas-sw/prism/pkg/frame"
)

func TestCmdPrefixLocate(t *testing.T) {
	f := frame.CmdPrefixFramer{}
	body := []byte{0xCC, 0x08, 0x01}

	cmd, seq, start, err := f.Locate(body)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if cmd != 0xCC {
		t.Fatalf("cmd = 0x%02X", cmd)
	}
	// cmd16 的关联号不在头部：由业务字段承载。
	if seq != 0 {
		t.Fatalf("seq = %d, want 0", seq)
	}
	if start != 1 {
		t.Fatalf("payloadStart = %d", start)
	}
	// 零拷贝：载荷切片与 body 共享底层数组
	payload := body[start:]
	if &payload[0] != &body[1] {
		t.Fatal("payload is not zero-copy")
	}
}

func TestCmdPrefixEmpty(t *testing.T) {
	f := frame.CmdPrefixFramer{}
	if _, _, _, err := f.Locate(nil); err == nil {
		t.Fatal("expected error on empty body")
	}
}

// TestFixedHeaderLocate 覆盖 cmd32 定长头的定位：2B cmd + 4B seq。
func TestFixedHeaderLocate(t *testing.T) {
	f := frame.FixedHeaderFramer{}
	body := make([]byte, frame.Cmd32HeadLen+3)
	binary.BigEndian.PutUint16(body[0:2], 0x1234)
	binary.BigEndian.PutUint32(body[2:6], 0xA1B2C3D4)
	copy(body[6:], []byte{0xAA, 0xBB, 0xCC})

	cmd, seq, start, err := f.Locate(body)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if cmd != 0x1234 {
		t.Fatalf("cmd = 0x%04X", cmd)
	}
	if seq != 0xA1B2C3D4 {
		t.Fatalf("seq = 0x%08X", seq)
	}
	if start != frame.Cmd32HeadLen {
		t.Fatalf("payloadStart = %d, want %d", start, frame.Cmd32HeadLen)
	}
	payload := body[start:]
	if len(payload) != 3 || payload[0] != 0xAA {
		t.Fatalf("payload = %x", payload)
	}
	if &payload[0] != &body[6] {
		t.Fatal("payload is not zero-copy")
	}
}

// TestFixedHeaderTooShort 验证头部不足时明确报错，而不是越界读取。
func TestFixedHeaderTooShort(t *testing.T) {
	f := frame.FixedHeaderFramer{}
	for n := 0; n < frame.Cmd32HeadLen; n++ {
		if _, _, _, err := f.Locate(make([]byte, n)); err == nil {
			t.Fatalf("len=%d: expected error", n)
		}
	}
}

// TestWholeBodyLocate 验证整帧透传：cmd/seq 均为 0，载荷从 0 开始。
func TestWholeBodyLocate(t *testing.T) {
	f := frame.WholeBodyFramer{}
	cmd, seq, start, err := f.Locate([]byte{1, 2, 3})
	if err != nil || cmd != 0 || seq != 0 || start != 0 {
		t.Fatalf("got cmd=%d seq=%d start=%d err=%v", cmd, seq, start, err)
	}
}
