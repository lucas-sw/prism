package interaction_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/lucas-sw/prism/pkg/interaction"
)

type strCodec struct{}

func (strCodec) Decode(_ uint32, payload []byte) (proto.Message, error) {
	return wrapperspb.String(string(payload)), nil
}
func (strCodec) Encode(_ uint32, msg proto.Message) ([]byte, error) {
	return []byte(msg.(*wrapperspb.StringValue).Value), nil
}
func (strCodec) Seq(uint32, proto.Message) uint64 { return 0 }

type traceMW struct {
	tag   string
	trace *[]string
}

func (m traceMW) Handle(c *interaction.Context, next interaction.Next) error {
	*m.trace = append(*m.trace, m.tag+":before")
	err := next(c)
	*m.trace = append(*m.trace, m.tag+":after")
	return err
}

type captureHook struct {
	mu     sync.Mutex
	events []interaction.Event
}

func (h *captureHook) OnFrame(e interaction.Event) {
	h.mu.Lock()
	h.events = append(h.events, e)
	h.mu.Unlock()
}

// TestMiddlewareOrder 验证单层中间件顺序：mw1 → mw2 → handler → mw2 → mw1。
func TestMiddlewareOrder(t *testing.T) {
	var trace []string
	hook := &captureHook{}

	h := func(c *interaction.Context) error {
		trace = append(trace, "handler")
		c.Resp = wrapperspb.String("pong")
		return nil
	}
	p := interaction.NewPipeline(strCodec{}, h, []interaction.Middleware{
		traceMW{"mw1", &trace}, traceMW{"mw2", &trace},
	}, hook)

	c := interaction.NewContext(context.Background(), nil, "dev-1", 0x01, 7, []byte("ping"))
	if err := p.Serve(c); err != nil {
		t.Fatalf("serve: %v", err)
	}

	want := "mw1:before,mw2:before,handler,mw2:after,mw1:after"
	if got := strings.Join(trace, ","); got != want {
		t.Fatalf("order = %s, want %s", got, want)
	}
	if string(c.ReplyRaw) != "pong" {
		t.Fatalf("reply = %q", c.ReplyRaw)
	}
	if len(hook.events) != 1 {
		t.Fatalf("hook events = %d", len(hook.events))
	}
	e := hook.events[0]
	if e.Dir != "in" || e.Cmd != 0x01 || e.Seq != 7 || e.ClientID != "dev-1" || e.Msg != "StringValue" || e.Err != nil {
		t.Fatalf("event = %+v", e)
	}
}

// TestOneWayNoReply 单向命令：Resp 为 nil 时不产生回包。
func TestOneWayNoReply(t *testing.T) {
	p := interaction.NewPipeline(strCodec{}, func(*interaction.Context) error { return nil }, nil, nil)
	c := interaction.NewContext(context.Background(), nil, "", 0x06, 0, []byte("x"))
	if err := p.Serve(c); err != nil {
		t.Fatal(err)
	}
	if c.ReplyRaw != nil {
		t.Fatalf("one-way must not reply, got %q", c.ReplyRaw)
	}
}
