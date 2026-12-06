package session

import (
	"errors"
	"net"
	"testing"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
)

func TestTableMatcher(t *testing.T) {
	m := NewTableMatcher(map[uint32]uint32{0x00: 0x80, 0x03: 0x83})
	if !m.IsReply(0x80) || m.IsReply(0x00) {
		t.Fatal("IsReply")
	}
	if _, ok := m.RequestOf(0x00); ok {
		t.Fatal("RequestOf on request should be false")
	}
	if req, ok := m.RequestOf(0x83); !ok || req != 0x03 {
		t.Fatalf("RequestOf = %v %v", req, ok)
	}
	if _, ok := m.ReplyOf(0x80); ok {
		t.Fatal("ReplyOf on reply should be false")
	}
	if r, ok := m.ReplyOf(0x00); !ok || r != 0x80 {
		t.Fatalf("ReplyOf = %v %v", r, ok)
	}
	if m.String() == "" {
		t.Fatal("String empty")
	}
}

func TestRegistryBindRules(t *testing.T) {
	r := NewPeerRegistry()
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	m := NewTableMatcher(map[uint32]uint32{0x00: 0x80})

	p1 := newPeer(c1, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, m)
	p2 := newPeer(c2, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, m)

	if err := r.Bind(p1, ""); !errors.Is(err, ErrReservedKey) {
		t.Fatalf("empty bind = %v", err)
	}
	if err := r.Bind(p1, "dev"); err != nil {
		t.Fatal(err)
	}
	if err := r.Bind(p2, "dev"); !errors.Is(err, ErrKeyInUse) {
		t.Fatalf("duplicate bind = %v", err)
	}
	if _, ok := r.To("dev"); !ok {
		t.Fatal("To")
	}
	if len(r.All()) != 0 {
		t.Fatal("unadded peers should not be listed")
	}
	r.Add(p1)
	if r.Len() != 1 {
		t.Fatalf("Len = %d", r.Len())
	}
	if d := r.Devices(); len(d) != 1 || d[0] != "dev" {
		t.Fatalf("Devices = %v", d)
	}
	r.Remove(p1)
	if r.Len() != 0 {
		t.Fatal("remove")
	}
	if _, ok := r.To("dev"); ok {
		t.Fatal("binding should be dropped")
	}
}

func TestPeerSendRules(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c2.Close()
	m := NewTableMatcher(map[uint32]uint32{0x00: 0x80})
	p := newPeer(c1, pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}, m)

	// 未声明的命令：既不是请求也没有应答 → ErrNoReply
	if err := p.Send(0x55, 0, nil); !errors.Is(err, ErrNoReply) {
		t.Fatalf("Send unknown = %v", err)
	}
	_ = p.Close()
	if err := p.Send(0x00, 0, nil); !errors.Is(err, ErrOffline) {
		t.Fatalf("Send closed = %v", err)
	}
}
