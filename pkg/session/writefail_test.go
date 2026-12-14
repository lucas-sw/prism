package session

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/wire"
)

// failWriteConn 让写方向固定失败，模拟半开链路。
type failWriteConn struct{ net.Conn }

func (c failWriteConn) Write([]byte) (int, error) { return 0, errors.New("write failed") }

// TestWriteFailureClosesPeer：写失败 → Done 关闭、reason=write、保留首错。
func TestWriteFailureClosesPeer(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	wc := failWriteConn{Conn: c1}
	m := NewTableMatcher(nil)
	p := newPeer(wc, pnet.NewFrameIO(wc, pnet.ModeStream, 0), wire.Cmd16(), m)
	p.start(nil)

	if err := p.writeFrame(wire.Frame{Cmd: 0x80, Payload: []byte("x")}); err == nil {
		t.Fatal("写失败应返回错误")
	}
	select {
	case <-p.Done():
	case <-time.After(time.Second):
		t.Fatal("写失败后 Done 未关闭")
	}
	if got := p.Reason(); got != "write" {
		t.Fatalf("reason=%q, want write", got)
	}
	if p.Err() == nil {
		t.Fatal("应保留首个错误")
	}
}

func TestCallDeadlineDuringWrite(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	p := newPeer(local, pnet.NewFrameIO(local, pnet.ModeStream, 0), wire.Cmd16(), NewTableMatcher(map[uint32]uint32{1: 0x81}))
	defer p.Close()
	if err := local.SetWriteDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}

	// 对端只读 cmd16 长度字段，让帧体阻塞在 Write。
	go io.CopyN(io.Discard, remote, 2)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, err := p.Call(ctx, 1, []byte("payload")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Call error = %v", err)
	}
	select {
	case <-p.Done():
	default:
		t.Fatal("半帧写入超时后连接仍可用")
	}
	if p.Reason() != "write" {
		t.Fatalf("close reason = %q", p.Reason())
	}
}

func TestCancelCallWaitingToWrite(t *testing.T) {
	local, remote := net.Pipe()
	defer remote.Close()
	m := NewTableMatcher(map[uint32]uint32{1: 0x81, 2: 0})
	p := newPeer(local, pnet.NewFrameIO(local, pnet.ModeStream, 0), wire.Cmd16(), m)
	defer p.Close()
	limit := time.Now().Add(2 * time.Second)
	if err := local.SetWriteDeadline(limit); err != nil {
		t.Fatal(err)
	}
	if err := remote.SetReadDeadline(limit); err != nil {
		t.Fatal(err)
	}
	go p.Send(2, nil)
	var header [2]byte
	if _, err := io.ReadFull(remote, header[:]); err != nil {
		t.Fatal(err)
	}

	// 前一帧仍在写。取消必须直接返回，不占用应答键，也不能关闭该连接。
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	timer := time.AfterFunc(50*time.Millisecond, cancel)
	defer timer.Stop()
	if _, err := p.Call(ctx, 1, []byte("canceled")); !errors.Is(err, context.Canceled) {
		t.Fatalf("Call error = %v", err)
	}
	var cmd [1]byte
	if _, err := io.ReadFull(remote, cmd[:]); err != nil || cmd[0] != 2 {
		t.Fatalf("first frame cmd=%d err=%v", cmd[0], err)
	}
	go p.Send(1, []byte("next"))
	frame, err := wire.Cmd16().ReadFrame(remote)
	if err != nil || frame.Cmd != 1 || string(frame.Payload) != "next" {
		t.Fatalf("next frame cmd=%d body=%q err=%v", frame.Cmd, frame.Payload, err)
	}
}
