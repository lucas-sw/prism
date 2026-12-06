package interaction

import (
	"context"
	"time"

	"google.golang.org/protobuf/proto"
)

// RetryPolicy 是出站重试策略（部署策略）。
type RetryPolicy struct {
	MaxAttempts int
	Backoff     time.Duration
}

func (p RetryPolicy) attempts() int {
	if p.MaxAttempts <= 1 {
		return 1
	}
	return p.MaxAttempts
}

// Egress 是出站统一入口：Call / Send / Reply。
type Egress struct {
	codec   Codec
	timeout time.Duration
	retry   RetryPolicy
	hook    Hook
}

// NewEgress 装配出站能力。
func NewEgress(codec Codec, timeout time.Duration, retry RetryPolicy, hook Hook) *Egress {
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	if hook == nil {
		hook = NopHook{}
	}
	return &Egress{codec: codec, timeout: timeout, retry: retry, hook: hook}
}

// Call 发送请求并解码回执。
func (e *Egress) Call(ctx context.Context, conn Conn, cmd uint32, req, resp proto.Message) error {
	seq := e.codec.Seq(cmd, req)
	start := time.Now()
	err := e.call(ctx, conn, cmd, seq, req, resp)
	e.hook.OnFrame(Event{Dir: "out", Cmd: cmd, Seq: seq, ClientID: conn.ClientID(), Msg: MessageName(req), Body: req, Dur: time.Since(start), Err: err})
	return err
}

func (e *Egress) call(ctx context.Context, conn Conn, cmd uint32, seq uint64, req, resp proto.Message) error {
	payload, err := e.codec.Encode(cmd, req)
	if err != nil {
		return err
	}
	var lastErr error
	for i := 0; i < e.retry.attempts(); i++ {
		if i > 0 && e.retry.Backoff > 0 {
			select {
			case <-time.After(e.retry.Backoff):
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		callCtx, cancel := context.WithTimeout(ctx, e.timeout)
		reply, err := conn.Call(callCtx, cmd, seq, payload)
		cancel()
		if err == nil {
			return proto.Unmarshal(reply, resp)
		}
		lastErr = err
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return lastErr
}

// Send 发送单向消息。
func (e *Egress) Send(ctx context.Context, conn Conn, cmd uint32, req proto.Message) error {
	seq := e.codec.Seq(cmd, req)
	start := time.Now()
	payload, err := e.codec.Encode(cmd, req)
	if err == nil {
		err = conn.Send(cmd, seq, payload)
	}
	e.hook.OnFrame(Event{Dir: "out", Cmd: cmd, Seq: seq, ClientID: conn.ClientID(), Msg: MessageName(req), Body: req, Dur: time.Since(start), Err: err})
	return err
}

// Reply 直接回执（不等待）。
func (e *Egress) Reply(ctx context.Context, conn Conn, cmd uint32, resp proto.Message) error {
	start := time.Now()
	payload, err := e.codec.Encode(cmd, resp)
	if err == nil {
		err = conn.Send(cmd, 0, payload)
	}
	e.hook.OnFrame(Event{Dir: "out", Cmd: cmd, ClientID: conn.ClientID(), Msg: MessageName(resp), Body: resp, Dur: time.Since(start), Err: err})
	return err
}
