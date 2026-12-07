package net_test

import (
	"net"
	"testing"
	"time"

	pnet "github.com/lucas-sw/prism/pkg/net"
)

// TestUDPSendReceive 验证 UDP 传输的基本收发。
func TestUDPSendReceive(t *testing.T) {
	tr := pnet.UDP{}

	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	addr := ln.Addr()

	// 服务端：接受一个连接并回显
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		buf := make([]byte, 1024)
		n, err := conn.Read(buf)
		if err != nil {
			return
		}
		_, _ = conn.Write(append([]byte("echo:"), buf[:n]...))
	}()

	cli, err := tr.Dial(addr)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cli.Close()

	if _, err := cli.Write([]byte("hi")); err != nil {
		t.Fatalf("write: %v", err)
	}

	_ = cli.SetReadDeadline(time.Now().Add(2 * time.Second))
	buf := make([]byte, 1024)
	n, err := cli.Read(buf)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(buf[:n]) != "echo:hi" {
		t.Fatalf("应答不符: %q", buf[:n])
	}
}

// TestDatagramWirerStrip 验证首尾魔数的校验与剥离。
func TestDatagramWirerStrip(t *testing.T) {
	w := pnet.DatagramWirer{Magic: []byte{0xFE}, Tail: []byte("RGKA"), Strip: true}

	// 组一帧并解回
	body := []byte("payload")
	var buf writerBuf
	if err := w.Wrap(&buf, body); err != nil {
		t.Fatal(err)
	}
	if string(buf) != "\xFEpayloadRGKA" {
		t.Fatalf("Wrap 结果不符: %q", string(buf))
	}

	got, err := w.Split(&readerBuf{data: buf})
	if err != nil {
		t.Fatalf("Split: %v", err)
	}
	if string(got) != "payload" {
		t.Fatalf("剥离后不符: %q", string(got))
	}
}

// TestDatagramWirerBadMagic 验证魔数不符时报错。
func TestDatagramWirerBadMagic(t *testing.T) {
	w := pnet.DatagramWirer{Magic: []byte{0xFE}}
	_, err := w.Split(&readerBuf{data: []byte("XXXX")})
	if err == nil {
		t.Fatal("魔数不符应报错")
	}
}

// writerBuf 是内存写入缓冲。
type writerBuf []byte

func (b *writerBuf) Write(p []byte) (int, error) {
	*b = append(*b, p...)
	return len(p), nil
}

// readerBuf 把一次读取返回全部数据（模拟 datagram）。
type readerBuf struct {
	data []byte
	done bool
}

func (r *readerBuf) Read(p []byte) (int, error) {
	if r.done {
		return 0, net.ErrClosed
	}
	r.done = true
	return copy(p, r.data), nil
}
