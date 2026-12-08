package net_test

import (
	"errors"
	"fmt"
	"net"
	"sync"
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

// TestUDPMultiClientNoCrosstalk：同一 listener 下两个客户端并发发送，
// 报文不得串包，且每个客户端只对应一条连接（Accept 恰好两次）。
func TestUDPMultiClientNoCrosstalk(t *testing.T) {
	tr := pnet.UDP{}
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	addr := ln.Addr()

	accepted := make(chan net.Conn, 8)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- c
		}
	}()

	c1, err := tr.Dial(addr)
	if err != nil {
		t.Fatalf("dial c1: %v", err)
	}
	defer c1.Close()
	c2, err := tr.Dial(addr)
	if err != nil {
		t.Fatalf("dial c2: %v", err)
	}
	defer c2.Close()

	const per = 20
	var wg sync.WaitGroup
	write := func(c net.Conn, tag string) {
		defer wg.Done()
		for i := 0; i < per; i++ {
			if _, err := c.Write([]byte(fmt.Sprintf("%s-%02d", tag, i))); err != nil {
				t.Errorf("write %s: %v", tag, err)
				return
			}
			time.Sleep(time.Millisecond)
		}
	}
	wg.Add(2)
	go write(c1, "a")
	go write(c2, "b")
	wg.Wait()

	var conns []net.Conn
	for len(conns) < 2 {
		select {
		case c := <-accepted:
			conns = append(conns, c)
		case <-time.After(2 * time.Second):
			t.Fatalf("只收到 %d 条连接", len(conns))
		}
	}
	// 两个客户端各发 20 包，不应再冒出第三条连接。
	select {
	case c := <-accepted:
		t.Fatalf("出现多余连接 %v（多客户端被判成多次建连）", c.RemoteAddr())
	case <-time.After(50 * time.Millisecond):
	}

	tags := map[string]int{}
	for _, c := range conns {
		_ = c.SetReadDeadline(time.Now().Add(2 * time.Second))
		tag := ""
		for i := 0; i < per; i++ {
			buf := make([]byte, 64)
			n, err := c.Read(buf)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			msg := string(buf[:n])
			if len(msg) < 1 {
				t.Fatalf("空报文")
			}
			got := msg[:1]
			if tag == "" {
				tag = got
			} else if tag != got {
				t.Fatalf("串包：同一连接先收到 %q 再收到 %q", tag, got)
			}
		}
		tags[tag]++
	}
	if len(tags) != 2 || tags["a"] != 1 || tags["b"] != 1 {
		t.Fatalf("两个客户端应各占一条连接，实际 %v", tags)
	}
}

// TestUDPReadTimeout：读超时返回实现 net.Error 的超时错误。
func TestUDPReadTimeout(t *testing.T) {
	tr := pnet.UDP{}
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	cli, err := tr.Dial(ln.Addr())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer cli.Close()
	if _, err := cli.Write([]byte("x")); err != nil {
		t.Fatalf("write: %v", err)
	}

	c, err := ln.Accept()
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	buf := make([]byte, 8)
	if _, err := c.Read(buf); err != nil { // 先取走唯一一包
		t.Fatalf("read: %v", err)
	}
	_ = c.SetReadDeadline(time.Now().Add(30 * time.Millisecond))
	_, err = c.Read(buf)
	var ne net.Error
	if !errors.As(err, &ne) || !ne.Timeout() {
		t.Fatalf("期望超时错误，实际 %v", err)
	}
}

// TestUDPAcceptAfterClose：监听关闭后 Accept 返回 ErrListenerClosed。
func TestUDPAcceptAfterClose(t *testing.T) {
	tr := pnet.UDP{}
	ln, err := tr.Listen("127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	if err := ln.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
	if _, err := ln.Accept(); !errors.Is(err, pnet.ErrListenerClosed) {
		t.Fatalf("期望 ErrListenerClosed，实际 %v", err)
	}
}
