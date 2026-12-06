package frame_test

import (
	"testing"

	"github.com/lucas-sw/prism/pkg/frame"
)

func TestCmdPrefixLocate(t *testing.T) {
	f := frame.CmdPrefixFramer{}
	body := []byte{0xCC, 0x08, 0x01}

	cmd, start, err := f.Locate(body)
	if err != nil {
		t.Fatalf("locate: %v", err)
	}
	if cmd != 0xCC {
		t.Fatalf("cmd = 0x%02X", cmd)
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
	if _, _, err := f.Locate(nil); err == nil {
		t.Fatal("expected error on empty body")
	}
}
