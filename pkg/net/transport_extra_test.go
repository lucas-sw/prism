package net

import (
	"bytes"
	"errors"
	"io"
	"net"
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

func TestWirerErrors(t *testing.T) {
	w := LengthPrefixWirer{}
	if _, err := w.Split(bytes.NewReader([]byte{0, 0})); !errors.Is(err, ErrEmptyFrame) {
		t.Fatalf("empty frame = %v", err)
	}
	if _, err := (LengthPrefixWirer{MaxFrame: 10}).Split(bytes.NewReader([]byte{0x00, 0xFF})); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("too large = %v", err)
	}
	if _, err := w.Split(bytes.NewReader(nil)); !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("short header = %v", err)
	}
	var buf bytes.Buffer
	if err := w.Wrap(&buf, nil); !errors.Is(err, ErrEmptyFrame) {
		t.Fatalf("wrap empty = %v", err)
	}
	small := LengthPrefixWirer{MaxFrame: 1}
	if err := small.Wrap(&buf, []byte{1, 2}); !errors.Is(err, ErrFrameTooLarge) {
		t.Fatalf("wrap large = %v", err)
	}
	if err := w.Wrap(&buf, []byte{1, 2, 3}); err != nil {
		t.Fatal(err)
	}
	body, err := w.Split(bytes.NewReader(buf.Bytes()))
	if err != nil || len(body) != 3 {
		t.Fatalf("roundtrip: %v %v", body, err)
	}
}

type failingConn struct{ net.Conn }

func (failingConn) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestWirerWriteError(t *testing.T) {
	w := LengthPrefixWirer{}
	if err := w.Wrap(failingConn{}, []byte{1}); err == nil {
		t.Fatal("expected write error")
	}
}
