package net_test

import (
	"bytes"
	"io"
	"testing"

	"github.com/lucas-sw/prism/pkg/net"
)

func TestLengthPrefixRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := net.LengthPrefixWirer{}
	body := []byte{0xCC, 0x01, 0x02, 0x03}

	if err := w.Wrap(&buf, body); err != nil {
		t.Fatalf("wrap: %v", err)
	}
	got, err := w.Split(&buf)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %x, want %x", got, body)
	}
}

func TestLengthPrefixRejects(t *testing.T) {
	w := net.LengthPrefixWirer{MaxFrame: 4}
	if err := w.Wrap(io.Discard, []byte{1, 2, 3, 4, 5}); err == nil {
		t.Fatal("expected too-large error")
	}
	if err := w.Wrap(io.Discard, nil); err == nil {
		t.Fatal("expected empty-frame error")
	}
}

func TestInProcessTransport(t *testing.T) {
	tr := net.NewInProcessTransport()
	ln, err := tr.Listen("mem://svc")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer func() { _ = ln.Close() }()

	client, err := tr.Dial("mem://svc")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	server, err := ln.Accept()
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	defer func() { _ = server.Close() }()

	// net.Pipe 是同步管道：写必须与读并发
	errc := make(chan error, 1)
	go func() {
		_, err := client.Write([]byte("ping"))
		errc <- err
	}()
	buf := make([]byte, 4)
	if _, err := io.ReadFull(server, buf); err != nil {
		t.Fatalf("read: %v", err)
	}
	if err := <-errc; err != nil {
		t.Fatalf("write: %v", err)
	}
	if string(buf) != "ping" {
		t.Fatalf("got %q", buf)
	}
}

func TestInProcessDuplicateListen(t *testing.T) {
	tr := net.NewInProcessTransport()
	if _, err := tr.Listen("mem://x"); err != nil {
		t.Fatal(err)
	}
	if _, err := tr.Listen("mem://x"); err == nil {
		t.Fatal("expected duplicate listen error")
	}
}

// TestLengthPrefix32RoundTrip 覆盖 cmd32 的 4 字节长度前缀。
func TestLengthPrefix32RoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := net.LengthPrefix32Wirer{}
	body := make([]byte, 6+2) // 2B cmd + 4B seq + 载荷
	copy(body, []byte{0x00, 0x10, 0x00, 0x00, 0x00, 0x07, 0xAA, 0xBB})

	if err := w.Wrap(&buf, body); err != nil {
		t.Fatalf("wrap: %v", err)
	}
	// 前缀必须是 4 字节大端，且只表示 body 长度。
	if got := buf.Bytes()[:4]; !bytes.Equal(got, []byte{0, 0, 0, 8}) {
		t.Fatalf("prefix = %x, want 00000008", got)
	}
	got, err := w.Split(&buf)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %x, want %x", got, body)
	}
}

func TestLengthPrefix32Rejects(t *testing.T) {
	w := net.LengthPrefix32Wirer{MaxFrame: 4}
	if err := w.Wrap(io.Discard, []byte{1, 2, 3, 4, 5}); err == nil {
		t.Fatal("expected too-large error")
	}
	if err := w.Wrap(io.Discard, nil); err == nil {
		t.Fatal("expected empty-frame error")
	}
}

// TestUnsizedDatagramRoundTrip 覆盖一报文一帧：不剥离、不追加任何字节。
func TestUnsizedDatagramRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	w := net.UnsizedDatagramWirer{}
	body := []byte{0x10, 0x00, 0x00, 0x00, 0x07, 0xAA}

	if err := w.Wrap(&buf, body); err != nil {
		t.Fatalf("wrap: %v", err)
	}
	if !bytes.Equal(buf.Bytes(), body) {
		t.Fatalf("wire = %x, want raw body %x", buf.Bytes(), body)
	}
	got, err := w.Split(&buf)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	if !bytes.Equal(got, body) {
		t.Fatalf("body = %x, want %x", got, body)
	}
}

func TestUnsizedDatagramRejects(t *testing.T) {
	w := net.UnsizedDatagramWirer{MaxFrame: 4}
	if err := w.Wrap(io.Discard, []byte{1, 2, 3, 4, 5}); err == nil {
		t.Fatal("expected too-large error")
	}
	if err := w.Wrap(io.Discard, nil); err == nil {
		t.Fatal("expected empty-frame error")
	}
}
