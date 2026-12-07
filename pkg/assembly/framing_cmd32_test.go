package assembly

import (
	"testing"

	pframe "github.com/lucas-sw/prism/pkg/frame"
	pnet "github.com/lucas-sw/prism/pkg/net"
)

// TestBuildWirerFraming 验证每种内置 framing 都能推导出配套的 L1/L2 实现。
func TestBuildWirerFraming(t *testing.T) {
	cases := []struct {
		framing string
		wantW   pnet.Wirer
		wantF   pframe.Framer
	}{
		{"cmd16", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}},
		{"length16", pnet.LengthPrefixWirer{}, pframe.CmdPrefixFramer{}},
		{"cmd32", pnet.LengthPrefix32Wirer{}, pframe.FixedHeaderFramer{}},
	}
	for _, c := range cases {
		w, err := buildWirer(c.framing)
		if err != nil {
			t.Fatalf("%s wirer: %v", c.framing, err)
		}
		if got, want := typeName(w), typeName(c.wantW); got != want {
			t.Fatalf("%s wirer = %s, want %s", c.framing, got, want)
		}
		f, err := buildFramer(c.framing)
		if err != nil {
			t.Fatalf("%s framer: %v", c.framing, err)
		}
		if got, want := typeName(f), typeName(c.wantF); got != want {
			t.Fatalf("%s framer = %s, want %s", c.framing, got, want)
		}
	}

	if _, err := buildWirer("cmd64"); err == nil {
		t.Fatal("未知 framing 应报错")
	}
	if _, err := buildFramer("cmd64"); err == nil {
		t.Fatal("未知 framing 应报错")
	}
}

// TestValidateAcceptsCmd32 验证 cmd32 通过配置校验。
func TestValidateAcceptsCmd32(t *testing.T) {
	c := Config{Service: ServiceConfig{Name: "s", Role: "server", Addr: "127.0.0.1:1"}}
	c.Protocol.Framing = "cmd32"
	c.Log.Level = "info"
	if err := c.Validate(); err != nil {
		t.Fatalf("cmd32 应通过校验: %v", err)
	}
}

func typeName(v any) string {
	switch v.(type) {
	case pnet.LengthPrefixWirer:
		return "LengthPrefixWirer"
	case pnet.LengthPrefix32Wirer:
		return "LengthPrefix32Wirer"
	case pnet.UnsizedDatagramWirer:
		return "UnsizedDatagramWirer"
	case pframe.CmdPrefixFramer:
		return "CmdPrefixFramer"
	case pframe.FixedHeaderFramer:
		return "FixedHeaderFramer"
	case pframe.WholeBodyFramer:
		return "WholeBodyFramer"
	}
	return "unknown"
}
