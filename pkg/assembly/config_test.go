package assembly

import (
	"os"
	"strings"
	"testing"
)

const emptyConfig = `[service]
name = "svc"
role = "server"
addr = "127.0.0.1:0"
`

func TestParseDefaults(t *testing.T) {
	c, err := Parse([]byte(emptyConfig))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if c.Protocol.Framing != "cmd16" || c.Protocol.Timeout != 5 {
		t.Fatalf("protocol defaults: %+v", c.Protocol)
	}
	if c.Log.Level != "info" {
		t.Fatalf("log level = %q", c.Log.Level)
	}
	if c.Service.ClientID != "" {
		t.Fatalf("device should default empty: %q", c.Service.ClientID)
	}
}

func TestParseClientDevice(t *testing.T) {
	c, err := Parse([]byte(`[service]
name = "dcps"
role = "client"
addr = "127.0.0.1:9000"
client_id = "DCPS-001"
`))
	if err != nil {
		t.Fatal(err)
	}
	if c.Service.ClientID != "DCPS-001" {
		t.Fatalf("client_id = %q", c.Service.ClientID)
	}
}

func TestParseUnknownFieldFails(t *testing.T) {
	bad := emptyConfig + "\n[models]\nlogging = true\n" // models 已删除
	_, err := Parse([]byte(bad))
	if err == nil {
		t.Fatal("expected unknown-key error")
	}
	if !strings.Contains(err.Error(), "unknown keys") || !strings.Contains(err.Error(), "models") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseValidation(t *testing.T) {
	cases := []string{
		"[service]\nname = \"\"\nrole = \"server\"\naddr = \":0\"\n",
		"[service]\nname = \"x\"\nrole = \"peer\"\naddr = \":0\"\n",
		"[service]\nname = \"x\"\nrole = \"server\"\naddr = \"\"\n",
		"[service]\nname = \"x\"\nrole = \"server\"\naddr = \":0\"\n[protocol]\nframing = \"bogus\"\n",
		"[service]\nname = \"x\"\nrole = \"server\"\naddr = \":0\"\n[log]\nlevel = \"trace\"\n",
	}
	for i, c := range cases {
		if _, err := Parse([]byte(c)); err == nil {
			t.Fatalf("case %d: expected validation error", i)
		}
	}
}

// TestExampleConfigsParse 确保示例配置始终可被严格解析，不会随字段变更腐化。
func TestExampleConfigsParse(t *testing.T) {
	cases := []struct {
		file string
		role string
	}{
		{"../../configs/example.client.toml", "client"},
		{"../../configs/example.server.toml", "server"},
	}
	for _, c := range cases {
		data, err := os.ReadFile(c.file)
		if err != nil {
			t.Fatalf("read %s: %v", c.file, err)
		}
		cfg, err := Parse(data)
		if err != nil {
			t.Fatalf("parse %s: %v", c.file, err)
		}
		if cfg.Service.Role != c.role {
			t.Fatalf("%s role = %q, want %q", c.file, cfg.Service.Role, c.role)
		}
	}
}
