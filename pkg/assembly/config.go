// Package assembly 是 L6 装配层。
//
// 唯一输入 prism.toml；唯一职责：把生成物 + 业务实现装配成可运行实例。
// 红线：Build 阶段严禁 Listen/Dial。
package assembly

import (
	"fmt"
	"os"
	"time"

	"github.com/BurntSushi/toml"
)

// Config 是 prism.toml 的严格映射：未知字段直接报错。
type Config struct {
	Service  ServiceConfig  `toml:"service"`
	Protocol ProtocolConfig `toml:"protocol"`
	Log      LogConfig      `toml:"log"`
	UI       UIConfig       `toml:"ui"`
}

// ServiceConfig 描述服务身份与端点。
type ServiceConfig struct {
	Name      string `toml:"name"`
	Role      string `toml:"role"` // server | client
	Addr      string `toml:"addr"`
	Device    string `toml:"device"`    // 客户端本端身份；服务端留空，由 bind 写入
	Reconnect string `toml:"reconnect"` // 客户端断线重拨间隔，如 "1s"；"0" 关闭

	ReconnectEvery time.Duration `toml:"-"`
}

// ProtocolConfig 描述线格式参数。
type ProtocolConfig struct {
	Framing  string `toml:"framing"`
	Timeout  int    `toml:"timeout"`
	Commands int    `toml:"commands"` // 仅用于横幅展示
}

// LogConfig 是日志级别。
// UIConfig 是内置观测面板配置；Addr 为空表示不启动。
type UIConfig struct {
	Addr string `toml:"addr"`
}

type LogConfig struct {
	Level string `toml:"level"` // debug | info | warn | error
}

// Load 读取并严格解析 prism.toml。
func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("prism/assembly: load: %w", err)
	}
	return Parse(data)
}

// Parse 严格解析：出现未知字段立即失败。
func Parse(data []byte) (Config, error) {
	var c Config
	md, err := toml.Decode(string(data), &c)
	if err != nil {
		return Config{}, fmt.Errorf("prism/assembly: validate: %w", err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, 0, len(und))
		for _, k := range und {
			keys = append(keys, k.String())
		}
		return Config{}, fmt.Errorf("prism/assembly: validate: unknown keys %v", keys)
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	if c.Service.Role == "client" {
		if c.Service.Reconnect == "" {
			c.Service.Reconnect = "1s"
		}
		d, err := time.ParseDuration(c.Service.Reconnect)
		if err != nil || d < 0 {
			return Config{}, fmt.Errorf("prism/assembly: validate: service.reconnect must be a duration, got %q", c.Service.Reconnect)
		}
		c.Service.ReconnectEvery = d
	}
	return c, nil
}

func (c *Config) applyDefaults() {
	if c.Protocol.Framing == "" {
		c.Protocol.Framing = "cmd16"
	}
	if c.Protocol.Timeout == 0 {
		c.Protocol.Timeout = 5
	}
	if c.Log.Level == "" {
		c.Log.Level = "info"
	}
}

// Validate 校验必填项与取值范围。
func (c Config) Validate() error {
	if c.Service.Name == "" {
		return fmt.Errorf("prism/assembly: validate: service.name is required")
	}
	switch c.Service.Role {
	case "server", "client":
	default:
		return fmt.Errorf("prism/assembly: validate: service.role must be server or client, got %q", c.Service.Role)
	}
	if c.Service.Addr == "" {
		return fmt.Errorf("prism/assembly: validate: service.addr is required")
	}
	switch c.Protocol.Framing {
	case "cmd16", "length16":
	default:
		return fmt.Errorf("prism/assembly: validate: unsupported framing %q", c.Protocol.Framing)
	}
	switch c.Log.Level {
	case "debug", "info", "warn", "error":
	default:
		return fmt.Errorf("prism/assembly: validate: unsupported log.level %q", c.Log.Level)
	}
	return nil
}
