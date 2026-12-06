package interaction_test

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"

	"github.com/lucas-sw/prism/pkg/interaction"
)

type byteCodec struct{}

func (byteCodec) Decode(_ uint32, p []byte) (proto.Message, error) {
	return wrapperspb.String(string(p)), nil
}
func (byteCodec) Encode(_ uint32, m proto.Message) ([]byte, error) {
	return []byte(m.(*wrapperspb.StringValue).Value), nil
}
func (byteCodec) Seq(_ uint32, m proto.Message) uint64 {
	if s, ok := m.(*wrapperspb.StringValue); ok {
		return uint64(len(s.Value))
	}
	return 0
}

type fakeConn struct {
	calls   atomic.Int64
	sends   atomic.Int64
	failFor int64
	reply   []byte
	sent    [][]byte
}

func (f *fakeConn) ClientID() string { return "dev-1" }

func (f *fakeConn) Call(_ context.Context, _ uint32, _ uint64, _ []byte) ([]byte, error) {
	n := f.calls.Add(1)
	if n <= f.failFor {
		return nil, errors.New("boom")
	}
	return f.reply, nil
}

func (f *fakeConn) Send(_ uint32, _ uint64, payload []byte) error {
	f.sends.Add(1)
	f.sent = append(f.sent, payload)
	return nil
}

func TestEgressRetry(t *testing.T) {
	reply, _ := proto.Marshal(wrapperspb.String("ok"))
	conn := &fakeConn{failFor: 1, reply: reply}
	eg := interaction.NewEgress(byteCodec{}, time.Second, interaction.RetryPolicy{MaxAttempts: 2}, nil)

	res := &wrapperspb.StringValue{}
	if err := eg.Call(context.Background(), conn, 0x01, wrapperspb.String("req"), res); err != nil {
		t.Fatalf("call: %v", err)
	}
	if res.Value != "ok" || conn.calls.Load() != 2 {
		t.Fatalf("res=%q attempts=%d", res.Value, conn.calls.Load())
	}
}

func TestEgressNoRetryByDefault(t *testing.T) {
	conn := &fakeConn{failFor: 1}
	eg := interaction.NewEgress(byteCodec{}, time.Second, interaction.RetryPolicy{}, nil)
	if err := eg.Call(context.Background(), conn, 0x01, wrapperspb.String("req"), &wrapperspb.StringValue{}); err == nil {
		t.Fatal("expected error")
	}
	if conn.calls.Load() != 1 {
		t.Fatalf("attempts = %d", conn.calls.Load())
	}
}

func TestEgressSendAndReply(t *testing.T) {
	conn := &fakeConn{}
	eg := interaction.NewEgress(byteCodec{}, time.Second, interaction.RetryPolicy{}, nil)

	if err := eg.Send(context.Background(), conn, 0x06, wrapperspb.String("t")); err != nil {
		t.Fatal(err)
	}
	if err := eg.Reply(context.Background(), conn, 0x4C, wrapperspb.String("a")); err != nil {
		t.Fatal(err)
	}
	if conn.sends.Load() != 2 || string(conn.sent[0]) != "t" || string(conn.sent[1]) != "a" {
		t.Fatalf("sent = %q", conn.sent)
	}
}
