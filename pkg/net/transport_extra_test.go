package net

import (
	"errors"
	"testing"
)

func TestTCPTransport(t *testing.T) {
	var tr TCP
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if ln.Addr() == "" {
		t.Fatal("empty addr")
	}

	done := make(chan struct{})
	go func() {
		defer close(done)
		c, err := tr.Dial(ln.Addr())
		if err == nil {
			_ = c.Close()
		}
	}()
	c, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	<-done
}

func TestInProcessErrors(t *testing.T) {
	tr := NewInProcessTransport()
	ln, err := tr.Listen("mem://x")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Listen("mem://x"); err == nil {
		t.Fatal("duplicate listen must fail")
	}
	if _, err := tr.Dial("mem://nope"); err == nil {
		t.Fatal("dial missing must fail")
	}
	c, err := tr.Dial("mem://x")
	if err != nil {
		t.Fatal(err)
	}
	s, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	_ = c.Close()
	_ = s.Close()

	if err := ln.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := ln.Accept(); !errors.Is(err, ErrListenerClosed) {
		t.Fatalf("accept after close = %v", err)
	}
	if _, err := tr.Dial("mem://x"); err == nil {
		t.Fatal("listener should be deregistered after close")
	}
	// 关闭后可重新监听同地址
	ln2, err := tr.Listen("mem://x")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln2.Close()
}
