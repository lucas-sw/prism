package assembly

import (
	"os"
	"strings"
	"testing"
	"time"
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

func TestCacheConfigDefaults(t *testing.T) {
	// [cache] 整段缺省时合法，默认值被归一化
	cfg, err := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"
`))
	if err != nil {
		t.Fatalf("缺省 [cache] 应合法: %v", err)
	}
	if cfg.Cache.Enabled {
		t.Fatal("默认不应启用 cache")
	}
	if cfg.Cache.Shards != 32 {
		t.Fatalf("默认 shards 应为 32，实际 %d", cfg.Cache.Shards)
	}
	if cfg.Cache.DefaultTTLDuration != 0 {
		t.Fatalf("默认 TTL 应为 0，实际 %v", cfg.Cache.DefaultTTLDuration)
	}
}

func TestCacheConfigValid(t *testing.T) {
	cfg, err := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"

[cache]
enabled = true
shards = 8
default_ttl = "5m"
max_entries = 1000
`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Cache.Enabled || cfg.Cache.Shards != 8 || cfg.Cache.MaxEntries != 1000 {
		t.Fatalf("解析结果不符: %+v", cfg.Cache)
	}
	if cfg.Cache.DefaultTTLDuration != 5*time.Minute {
		t.Fatalf("default_ttl 解析错误: %v", cfg.Cache.DefaultTTLDuration)
	}
}

func TestCacheConfigInvalid(t *testing.T) {
	base := `[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"

[cache]
`
	cases := []struct {
		name  string
		extra string
	}{
		{"非法 default_ttl", `default_ttl = "abc"` + "\n"},
		{"负数 default_ttl", `default_ttl = "-1s"` + "\n"},
		{"负数 shards", `shards = -1` + "\n"},
		{"负数 max_entries", `max_entries = -5` + "\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Parse([]byte(base + c.extra)); err == nil {
				t.Fatalf("%s 应被拒绝", c.name)
			}
		})
	}
}

func TestCacheConfigUnknownKey(t *testing.T) {
	_, err := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"

[cache]
enabled = true
bogus = 1
`))
	if err == nil {
		t.Fatal("未知键应被拒绝")
	}
}

func TestDBConfigDefaults(t *testing.T) {
	cfg, err := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"
`))
	if err != nil {
		t.Fatalf("缺省 [db] 应合法: %v", err)
	}
	if cfg.DB.Enabled {
		t.Fatal("默认不应启用 db")
	}
}

func TestDBConfigValid(t *testing.T) {
	cfg, err := Parse([]byte(`[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"

[db]
enabled = true
log_sql = true
slow_threshold = "500ms"
busy_timeout = "10s"
max_read_conns = 4
`))
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.DB.Enabled || !cfg.DB.LogSQL || cfg.DB.MaxReadConns != 4 {
		t.Fatalf("解析结果不符: %+v", cfg.DB)
	}
	if cfg.DB.DSN != "data/svc.db" {
		t.Fatalf("dsn 默认值错误: %q", cfg.DB.DSN)
	}
	if cfg.DB.DDLDir != "ddl" {
		t.Fatalf("ddl_dir 默认值错误: %q", cfg.DB.DDLDir)
	}
	if cfg.DB.SlowThresholdDuration != 500*time.Millisecond || cfg.DB.BusyTimeoutDuration != 10*time.Second {
		t.Fatalf("时长解析错误: %+v", cfg.DB)
	}
}

func TestDBConfigInvalid(t *testing.T) {
	base := `[service]
name = "svc"
role = "server"
addr = "127.0.0.1:1"

[db]
enabled = true
`
	cases := []struct {
		name  string
		extra string
	}{
		{"非法 slow_threshold", `slow_threshold = "abc"` + "\n"},
		{"负数 slow_threshold", `slow_threshold = "-1ms"` + "\n"},
		{"非法 busy_timeout", `busy_timeout = "xyz"` + "\n"},
		{"负数 max_read_conns", `max_read_conns = -1` + "\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if _, err := Parse([]byte(base + c.extra)); err == nil {
				t.Fatalf("%s 应被拒绝", c.name)
			}
		})
	}
}

// TestValidateClientRequiresClientID 验证 client 角色必须声明 client_id。
// 为空时 session.Dial 会把空身份写入连接，对端无法绑定且 To() 找不到 peer，
// 属于静默失效，必须在配置校验阶段拦住。
func TestValidateClientRequiresClientID(t *testing.T) {
	base := Config{
		Service:  ServiceConfig{Name: "gw", Role: "client", Addr: "127.0.0.1:19400"},
		Protocol: ProtocolConfig{Framing: "cmd16"},
		Log:      LogConfig{Level: "info"},
	}

	err := base.Validate()
	if err == nil {
		t.Fatal("client 无 client_id 应报错")
	}
	if !strings.Contains(err.Error(), "client_id") || !strings.Contains(err.Error(), "Hint:") {
		t.Fatalf("错误应指出 client_id 且带 Hint，得到: %v", err)
	}

	ok := base
	ok.Service.ClientID = "gw-001"
	if err := ok.Validate(); err != nil {
		t.Fatalf("有 client_id 时不应报错: %v", err)
	}

	// server 端不要求 client_id（身份由 bind 命令写入）。
	srv := Config{
		Service:  ServiceConfig{Name: "srv", Role: "server", Addr: "127.0.0.1:19400"},
		Protocol: ProtocolConfig{Framing: "cmd16"},
		Log:      LogConfig{Level: "info"},
	}
	if err := srv.Validate(); err != nil {
		t.Fatalf("server 不应要求 client_id: %v", err)
	}
}
