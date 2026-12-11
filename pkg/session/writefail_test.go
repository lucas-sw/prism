package session

import (
	"errors"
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
