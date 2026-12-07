package interaction_test

import (
	"context"
	"testing"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// TestEnvelopeMetaRoundTrip 验证元信息可注入并从 context 取回。
func TestEnvelopeMetaRoundTrip(t *testing.T) {
	meta := interaction.EnvelopeMeta{
		Cmd: 0x11, ReqID: 42, SrcTermID: 100, DstTermID: 200,
	}
	ctx := interaction.WithEnvelopeMeta(context.Background(), meta)

	got, ok := interaction.EnvelopeMetaFrom(ctx)
	if !ok {
		t.Fatal("应能取回元信息")
	}
	if got != meta {
		t.Fatalf("元信息不一致: %+v", got)
	}
}

// TestEnvelopeMetaAbsent 验证未注入时返回 false（业务层据此判断信封是否启用）。
func TestEnvelopeMetaAbsent(t *testing.T) {
	_, ok := interaction.EnvelopeMetaFrom(context.Background())
	if ok {
		t.Fatal("未注入时不应返回元信息")
	}
}

// TestEnvelopeMetaNilContext 验证 nil context 不 panic。
func TestEnvelopeMetaNilContext(t *testing.T) {
	//nolint:staticcheck // 刻意传入 nil 验证健壮性
	_, ok := interaction.EnvelopeMetaFrom(nil)
	if ok {
		t.Fatal("nil context 不应返回元信息")
	}
	ctx := interaction.WithEnvelopeMeta(nil, interaction.EnvelopeMeta{Cmd: 1})
	got, ok := interaction.EnvelopeMetaFrom(ctx)
	if !ok || got.Cmd != 1 {
		t.Fatal("nil context 注入应回退到 Background")
	}
}

// TestContextMeta 验证 Context.Meta 便捷方法。
func TestContextMeta(t *testing.T) {
	meta := interaction.EnvelopeMeta{Cmd: 0x91, ReqID: 7, SrcTermID: 5, DstTermID: 6}
	parent := interaction.WithEnvelopeMeta(context.Background(), meta)

	c := interaction.NewContext(parent, nil, "dev", 0x91, 7, nil)
	got, ok := c.Meta()
	if !ok {
		t.Fatal("Context.Meta 应返回元信息")
	}
	if got != meta {
		t.Fatalf("元信息不一致: %+v", got)
	}
}

// TestContextMetaNilReceiver 验证 nil Context 不 panic。
func TestContextMetaNilReceiver(t *testing.T) {
	var c *interaction.Context
	if _, ok := c.Meta(); ok {
		t.Fatal("nil Context 不应返回元信息")
	}
}

// TestContextMetaWithoutEnvelope 验证未启用信封时业务层得到 false。
func TestContextMetaWithoutEnvelope(t *testing.T) {
	c := interaction.NewContext(context.Background(), nil, "dev", 0x11, 1, nil)
	if _, ok := c.Meta(); ok {
		t.Fatal("未注入时应返回 false")
	}
}
