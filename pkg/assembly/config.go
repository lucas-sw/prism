// Package assembly 是 L6 装配层。
//
// 唯一输入 prism.toml；唯一职责：把生成物 + 业务实现装配成可运行实例。
// 红线：Build 阶段严禁 Listen/Dial。
package assembly

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
)

// Config 是 prism.toml 的严格映射：未知字段直接报错。
type Config struct {
	Service  ServiceConfig  `toml:"service"`
	Protocol ProtocolConfig `toml:"protocol"`
	Log      LogConfig      `toml:"log"`
	UI       UIConfig       `toml:"ui"`
	Cache    CacheConfig    `toml:"cache"`
	DB       DBConfig       `toml:"db"`
}

// DBConfig 描述可选 SQLite 数据层属性。
// 框架运行时不直接使用 DB；该配置由生成器生成的 main.go 消费，
// 用来初始化 pkg/db 并把 Store 注入 p 层。
type DBConfig struct {
	Enabled       bool   `toml:"enabled"`        // 是否启用 db 层，默认 false
	DSN           string `toml:"dsn"`            // SQLite 文件路径，默认 data/<service.name>.db
	DDLDir        string `toml:"ddl_dir"`        // ddl 目录，默认 ddl
	LogSQL        bool   `toml:"log_sql"`        // 是否逐条打印 SQL，默认 false
	SlowThreshold string `toml:"slow_threshold"` // 慢查询阈值，默认 200ms
	MaxReadConns  int    `toml:"max_read_conns"` // 读池上限，0 表示按 CPU 自动
	BusyTimeout   string `toml:"busy_timeout"`   // 锁等待超时，默认 5s

	SlowThresholdDuration time.Duration `toml:"-"`
	BusyTimeoutDuration   time.Duration `toml:"-"`
}

// CacheConfig 描述可选内存缓存层的属性。
// 框架运行时不直接使用缓存；该配置由生成器生成的 main.go 消费，
// 用来初始化 pkg/cache 并注入 handler。
type CacheConfig struct {
	Enabled    bool   `toml:"enabled"`     // 是否启用 cache 层并注入 handler，默认 false
	Shards     int    `toml:"shards"`      // 分片数，默认 32
	DefaultTTL string `toml:"default_ttl"` // 默认过期时间（如 "5m"、"0"），空或 "0" 表示永不过期
	MaxEntries int    `toml:"max_entries"` // 最大条目数上限，0 表示不限制

	DefaultTTLDuration time.Duration `toml:"-"`
}

// ServiceConfig 描述服务身份与端点。
type ServiceConfig struct {
	Name      string `toml:"name"`
	Role      string `toml:"role"` // server | client
	Addr      string `toml:"addr"`
	ClientID  string `toml:"client_id"` // 客户端唯一业务身份；服务端留空，由 bind 写入
	Reconnect string `toml:"reconnect"` // 客户端断线重拨间隔，如 "1s"；"0" 关闭

	ReconnectEvery time.Duration `toml:"-"`
}

// ProtocolConfig 描述线格式参数。
type ProtocolConfig struct {
	Framing  string `toml:"framing"`
	Timeout  int    `toml:"timeout"`
	Commands int    `toml:"commands"` // 仅用于横幅展示
}

// UIConfig 是观测面板的接入配置。
//
// 框架核心不含面板实现，这里只描述「往哪推、由谁关」：
//   - Addr 非空时本进程自己挂一个监听（见 Runtime.Subscribe）；
//   - Addr 为空且 Enabled 为真时，只对外暴露订阅端点（见 Runtime.Hook），
//     由外部进程（如 prismtt serve）驱动面板；
//   - Enabled 为假或整段缺省时完全不产生观测副作用。
type UIConfig struct {
	Enabled bool   `toml:"enabled"`
	Addr    string `toml:"addr"`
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
// isProtocolDeclKey 判断该键是否属于协议声明（[protocol] 下的路由与生成期字段）。
// 运行时会读取 [service]/[log]/[ui] 与 [protocol] 的运行参数，其余段一律忽略。
// [ui] 只声明「是否对外暴露观测端点」（enabled / addr），面板实现不在框架内。
func isProtocolDeclKey(key string) bool {
	if key == "command" || strings.HasPrefix(key, "command.") ||
		strings.HasPrefix(key, "command[") {
		return true
	}
	// 生成期声明段 [prism]（角色、掩码、路由）
	if key == "prism" || strings.HasPrefix(key, "prism.") {
		return true
	}
	if strings.HasPrefix(key, "protocol.") {
		rest := strings.TrimPrefix(key, "protocol.")
		// 运行时认识的字段
		for _, k := range []string{"framing", "timeout"} {
			if rest == k {
				return false
			}
		}
		return true // roles/reply_mask/addr/client.xxx/server.xxx 等生成期字段
	}
	return false
}

func Parse(data []byte) (Config, error) {
	var c Config
	md, err := toml.Decode(string(data), &c)
	if err != nil {
		return Config{}, fmt.Errorf("prism/assembly: validate: %w", err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, 0, len(und))
		for _, k := range und {
			// 协议声明段（路由/生成期字段）由生成器消费，运行时可忽略
			if isProtocolDeclKey(k.String()) {
				continue
			}
			keys = append(keys, k.String())
		}
		if len(keys) > 0 {
			return Config{}, fmt.Errorf("prism/assembly: validate: unknown keys %v", keys)
		}
	}
	c.applyDefaults()
	if err := c.Validate(); err != nil {
		return Config{}, err
	}
	if err := c.validateUI(); err != nil {
		return Config{}, err
	}
	if err := c.validateCache(); err != nil {
		return Config{}, err
	}
	if err := c.validateDB(); err != nil {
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

// validateUI 在解析阶段统一补齐 ui.addr 的实际取值；
// 写进了 ui.addr、但没写 ui.enabled 的旧配置（如已生成工程的 proto/*.toml）等效于 enabled = true。
func (c *Config) validateUI() error {
	if c.UI.Addr == "" {
		if c.UI.Enabled {
			return fmt.Errorf("prism/assembly: validate: ui.enabled requires ui.addr (set ui.addr, or drop ui.enabled to push frames to an external observer)")
		}
		return nil
	}
	if !strings.Contains(c.UI.Addr, ":") {
		return fmt.Errorf("prism/assembly: validate: ui.addr must be host:port, got %q", c.UI.Addr)
	}
	c.UI.Enabled = true
	return nil
}

// validateCache 校验并归一化 [cache] 配置。
// 整段缺省或 enabled=false 时完全合法，不产生任何副作用。
func (c *Config) validateCache() error {
	if c.Cache.Shards < 0 {
		return fmt.Errorf("prism/assembly: validate: cache.shards must be >= 0, got %d", c.Cache.Shards)
	}
	if c.Cache.MaxEntries < 0 {
		return fmt.Errorf("prism/assembly: validate: cache.max_entries must be >= 0, got %d", c.Cache.MaxEntries)
	}
	if c.Cache.Shards == 0 {
		c.Cache.Shards = 32
	}
	if c.Cache.DefaultTTL != "" && c.Cache.DefaultTTL != "0" {
		d, err := time.ParseDuration(c.Cache.DefaultTTL)
		if err != nil || d < 0 {
			return fmt.Errorf("prism/assembly: validate: cache.default_ttl must be a duration, got %q", c.Cache.DefaultTTL)
		}
		c.Cache.DefaultTTLDuration = d
	}
	return nil
}

// validateDB 校验并归一化 [db] 配置。整段缺省或 enabled=false 时完全合法。
func (c *Config) validateDB() error {
	if c.DB.MaxReadConns < 0 {
		return fmt.Errorf("prism/assembly: validate: db.max_read_conns must be >= 0, got %d", c.DB.MaxReadConns)
	}
	if !c.DB.Enabled {
		// 未启用时仍解析时长，便于业务提前校验配置书写
		if _, err := parseOptDuration(c.DB.SlowThreshold, "db.slow_threshold"); err != nil {
			return err
		}
		_, err := parseOptDuration(c.DB.BusyTimeout, "db.busy_timeout")
		return err
	}
	if c.DB.DSN == "" {
		c.DB.DSN = "data/" + c.Service.Name + ".db"
	}
	if c.DB.DDLDir == "" {
		c.DB.DDLDir = "ddl"
	}
	slow, err := parseOptDuration(c.DB.SlowThreshold, "db.slow_threshold")
	if err != nil {
		return err
	}
	if slow > 0 {
		c.DB.SlowThresholdDuration = slow
	}
	busy, err := parseOptDuration(c.DB.BusyTimeout, "db.busy_timeout")
	if err != nil {
		return err
	}
	if busy > 0 {
		c.DB.BusyTimeoutDuration = busy
	}
	return nil
}

// parseOptDuration 解析可选时长；空串返回 0。
func parseOptDuration(v, field string) (time.Duration, error) {
	if v == "" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, fmt.Errorf("prism/assembly: validate: %s must be a duration, got %q", field, v)
	}
	return d, nil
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
	// client 必须以身份上网：session.Dial 会把该值直接作为连接身份，
	// 为空时对端无法绑定，To(clientID) 也永远找不到该 peer（静默失效）。
	if c.Service.Role == "client" && c.Service.ClientID == "" {
		return fmt.Errorf("[assembly:validate] service.client_id is required when role = \"client\" -> Hint: 在 prism.toml 的 [services.<name>] 下设置 client_id，如 client_id = \"gw-001\"")
	}
	// 空值表示「由协议描述符 Protocol.Framing() 决定」，Build 阶段解析。
	switch c.Protocol.Framing {
	case "", "cmd16", "length16", "cmd32", "envelope":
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
