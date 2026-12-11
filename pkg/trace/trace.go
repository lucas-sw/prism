// Package trace 提供请求级追踪标识（trace id）的生成与上下文传播。
//
// 只做一件事：让同一次请求在日志、DB、缓存、跨服务调用里共享一个 id。
// 不依赖 OpenTelemetry；需要接入时用 ID 作为 trace_id 传给 OTel 即可。
package trace

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

type ctxKey struct{}

// New 返回 32 位十六进制 trace id（16 字节随机）。
func New() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// With 把 trace id 放进上下文；id 为空时原样返回。
func With(ctx context.Context, id string) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return ctx
	}
	return context.WithValue(ctx, ctxKey{}, id)
}

// From 取出上下文里的 trace id；没有时返回空串。
func From(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	if id, ok := ctx.Value(ctxKey{}).(string); ok {
		return id
	}
	return ""
}

// Ensure 保证上下文里有 trace id：已有则沿用，没有则新建。
func Ensure(ctx context.Context) (context.Context, string) {
	if ctx == nil {
		ctx = context.Background()
	}
	if id := From(ctx); id != "" {
		return ctx, id
	}
	id := New()
	return With(ctx, id), id
}
