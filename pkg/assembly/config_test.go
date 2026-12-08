package assembly

import "testing"

func baseConfig() Config {
	return Config{
		Service:  ServiceConfig{Name: "srv", Role: "server", Addr: "mem://rt"},
		Protocol: ProtocolConfig{Framing: "cmd16", Timeout: 3},
		Log:      LogConfig{Level: "info"},
	}
}

func TestValidateDefaults(t *testing.T) {
	if err := baseConfig().Validate(); err != nil {
		t.Fatalf("默认配置应合法: %v", err)
	}
}

func TestValidateClientRequiresClientID(t *testing.T) {
	cfg := baseConfig()
	cfg.Service.Role = "client"
	if err := cfg.Validate(); err == nil {
		t.Fatal("client 缺 client_id 必须报错")
	}
	cfg.Service.ClientID = "dev"
	if err := cfg.Validate(); err != nil {
		t.Fatalf("补齐 client_id 后应合法: %v", err)
	}
}

func TestValidateRequiredFields(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"缺 name", func(c *Config) { c.Service.Name = "" }},
		{"role 非法", func(c *Config) { c.Service.Role = "peer" }},
		{"缺 addr", func(c *Config) { c.Service.Addr = "" }},
		{"framing 非法", func(c *Config) { c.Protocol.Framing = "cmd8" }},
		{"log level 非法", func(c *Config) { c.Log.Level = "trace" }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := baseConfig()
			c.mutate(&cfg)
			if err := cfg.Validate(); err == nil {
				t.Fatal("expected error")
			}
		})
	}
}

func TestValidateAcceptsEmptyOptionalFields(t *testing.T) {
	// framing 留空表示「由协议描述符决定」，log.level 留空等价 info。
	cfg := baseConfig()
	cfg.Protocol.Framing = ""
	cfg.Log.Level = ""
	if err := cfg.Validate(); err != nil {
		t.Fatalf("空的可选项应合法: %v", err)
	}
}
