package interaction

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

func TestContextValues(t *testing.T) {
	c := NewContext(context.Background(), nil, "dev", 1, 0, nil)
	c.Set("k", "v")
	if got, ok := c.Get("k"); !ok || got != "v" {
		t.Fatalf("Get = %v", got)
	}
	if c.Ctx() == nil {
		t.Fatal("Ctx nil")
	}
}

func TestNopHook(t *testing.T) {
	NopHook{}.OnFrame(Event{})
}

func TestMessageName(t *testing.T) {
	if got := MessageName(nil); got != "" {
		t.Fatalf("nil = %q", got)
	}
	if got := MessageName(wrapperspb.String("x")); got != "StringValue" {
		t.Fatalf("name = %q", got)
	}
}

func TestNewEgressDefaults(t *testing.T) {
	eg := NewEgress(stubCodec{}, 0, RetryPolicy{}, nil)
	if eg == nil {
		t.Fatal("nil egress")
	}
	eg2 := NewEgress(stubCodec{}, time.Second, RetryPolicy{MaxAttempts: 2, Backoff: time.Millisecond}, nil)
	if eg2 == nil {
		t.Fatal("nil egress 2")
	}
}

type stubCodec struct{}

func (stubCodec) Decode(cmd uint32, b []byte) (proto.Message, error) {
	return wrapperspb.String(string(b)), nil
}
func (stubCodec) Encode(cmd uint32, m proto.Message) ([]byte, error) {
	return []byte(m.(*wrapperspb.StringValue).Value), nil
}
func (stubCodec) Seq(cmd uint32, m proto.Message) uint64 { return 0 }

func TestPipelineErrors(t *testing.T) {
	// handler 返回错误：Serve 应把错误写回 Context
	p := NewPipeline(stubCodec{}, func(c *Context) error { return errors.New("boom") }, nil, nil)
	c := NewContext(context.Background(), nil, "d", 1, 0, []byte("x"))
	if err := p.Serve(c); err == nil {
		t.Fatal("expected handler error")
	}

	// 无 handler：直接返回
	p2 := NewPipeline(stubCodec{}, nil, nil, nil)
	if err := p2.Serve(NewContext(context.Background(), nil, "d", 1, 0, nil)); err != nil {
		t.Fatal(err)
	}
}

func TestSchedulerControl(t *testing.T) {
	s := NewScheduler()
	task := &fakeTask{name: "t", interval: time.Hour}
	if err := s.Add(task); err != nil {
		t.Fatal(err)
	}
	if err := s.Add(task); !errors.Is(err, ErrDuplicateTask) {
		t.Fatalf("dup = %v", err)
	}
	if err := s.Add(nil); err == nil {
		t.Fatal("nil task")
	}
	s.Start()
	s.Pause()
	s.Resume()
	if err := s.SetInterval("t", time.Minute); err != nil {
		t.Fatal(err)
	}
	s.SetEnabled("t", false)
	s.SetEnabled("t", true)
	s.Stop()
	if err := s.SetInterval("nope", time.Second); !errors.Is(err, ErrNoTask) {
		t.Fatalf("missing task = %v", err)
	}
}

type fakeTask struct {
	name     string
	interval time.Duration
}

func (f *fakeTask) Name() string                { return f.name }
func (f *fakeTask) Interval() time.Duration     { return f.interval }
func (f *fakeTask) Run(c *Context) error        { return nil }
func (f *fakeTask) SetInterval(d time.Duration) { f.interval = d }
