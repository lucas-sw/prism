package ir

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// 本文件只做一件事：把 TOML 解析成 RawService / RawSpec。
//
// 归一化（默认值、方向、时长解析、命令号）全部在 builder.go 完成，
// 保证「解析」与「决策」两层互不越界。

// RawService 是一份端点契约的原始解析结果。
type RawService struct {
	HTTPProxy httpProxyRaw
	Source    string
	Dir       string
	Name      string
	Listen    string
	Dial      string
	Reconnect string
	Timeout   string
	Lease     string
	Order     int `toml:"order"`
	Proto     string
	CodecName string
	CodecOpts map[string]any
	// CodecFile 是 [codec] file = "..." 声明的自写 codec 文件路径（已解析成绝对路径）。
	CodecFile string
	Cache     cacheRaw
	DB        dbRaw
	Routes    []RawRoute
	Tasks     []taskRaw
	UsedSpec  string
}

// RawSpec 是一份纯契约文件（被 use 复用）。
type RawSpec struct {
	Source    string
	Proto     string
	CodecName string
	CodecOpts map[string]any
	Routes    []RawRoute
}

// httpProxyRaw 是 [httpproxy] 的 TOML 形态：随服务启动的边缘文件代理。
type httpProxyRaw struct {
	Enabled         bool         `toml:"enabled"`
	ListenAddr      string       `toml:"listen_addr"`
	DownloadBaseURL string       `toml:"download_base_url"`
	OSSOrigins      ossAddresses `toml:"oss_origins"`
	USBDir          string       `toml:"usb_dir"`
	CacheDir        string       `toml:"cache_dir"`
	CADir           string       `toml:"ca_dir"`
	MaxSizeMB       int64        `toml:"max_size_mb"`
	OSSAK           string       `toml:"oss_ak"`
	OSSSK           string       `toml:"oss_sk"`

	// 旧键仅在解码时兼容，后续装配统一使用上面的字段。
	LegacyAddr     string       `toml:"addr"`
	LegacySelfAddr string       `toml:"self_addr"`
	LegacyOSS      ossAddresses `toml:"oss"`
}

// ossAddresses 把旧的单地址和 TOML 数组统一解析为切片。
type ossAddresses []string

// UnmarshalTOML 保留声明顺序，不允许空数组或混入非字符串。
func (a *ossAddresses) UnmarshalTOML(value any) error {
	switch v := value.(type) {
	case string:
		if v != "" {
			*a = []string{v}
		}
	case []any:
		if len(v) == 0 {
			return fmt.Errorf("httpproxy.oss_origins must not be empty")
		}
		list := make([]string, len(v))
		for i, raw := range v {
			s, ok := raw.(string)
			if !ok {
				return fmt.Errorf("httpproxy.oss_origins[%d] must be a string", i)
			}
			list[i] = s
		}
		*a = list
	default:
		return fmt.Errorf("httpproxy.oss_origins must be a string or string array")
	}
	return nil
}

// RawRoute 是一条原始路由（命令号可为 int 或 string）。
type RawRoute struct {
	From       string
	Cmd        any
	RespCmd    any
	Req        string
	Resp       string
	Bind       string
	BindMethod string
	// Public 为真时生成对外 API（其他服务经 app.<Svc> 调用）。
	Public bool
	// IntervalTask 是 interval_from 要改的任务名（登录帧下发周期时必填或可推导）。
	IntervalTask string
	// Trigger 是发送时机；写 [route.trigger] 子表或内联表（旧写法，已由 kind 取代）。
	Trigger *triggerRaw
	// Kind 是处理器形态：handle / notify / once / periodic。
	Kind string
	// Interval 是 periodic 的默认周期。
	Interval string
	// IntervalFrom 指应答消息里可覆盖周期的字段名。
	IntervalFrom string
}

// taskRaw 是 [[task]] 的 TOML 形态：不绑报文的本地周期任务。
type taskRaw struct {
	Name     string `toml:"name"`
	Interval string `toml:"interval"`
}

// triggerRaw 是 [route.trigger] 的 TOML 形态。
type triggerRaw struct {
	LoginAfter string `toml:"login_after"`
	Interval   string `toml:"interval"`
}

// cacheRaw 是 [cache] 的 TOML 形态（服务级）。
type cacheRaw struct {
	Enabled    bool   `toml:"enabled"`
	Shards     int    `toml:"shards"`
	TTL        string `toml:"ttl"`
	MaxEntries int    `toml:"max_entries"`
}

// dbRaw 是 [db] 的 TOML 形态（服务级）。
type dbRaw struct {
	Enabled       bool   `toml:"enabled"`
	DSN           string `toml:"dsn"`
	LogSQL        bool   `toml:"log_sql"`
	SlowThreshold string `toml:"slow_threshold"`
	BusyTimeout   string `toml:"busy_timeout"`
	MaxReadConns  int    `toml:"max_read_conns"`
}

// routeRaw 是 [[route]] 的 TOML 形态。
type routeRaw struct {
	From         string      `toml:"from"`
	Req          string      `toml:"req"`
	Resp         string      `toml:"resp"`
	Cmd          any         `toml:"req_cmd"`
	RespCmd      any         `toml:"resp_cmd"`
	Bind         string      `toml:"bind"`
	BindMethod   string      `toml:"bind_method"` // 登录身份的业务校验规则名（见 ir.BindRules）
	Public       bool        `toml:"public"`
	Trigger      *triggerRaw `toml:"trigger"`
	Kind         string      `toml:"kind"`
	Interval     string      `toml:"interval"`
	IntervalFrom string      `toml:"interval_from"`
	IntervalTask string      `toml:"interval_task"`
}

// fileRaw 是一份 TOML 的解析形态。
type fileRaw struct {
	Name      string       `toml:"name"`
	Use       string       `toml:"use"`
	Listen    string       `toml:"listen"`
	Dial      string       `toml:"dial"`
	Reconnect string       `toml:"reconnect"`
	Timeout   string       `toml:"timeout"`
	Lease     string       `toml:"lease"`
	Order     int          `toml:"order"`
	Proto     string       `toml:"proto"`
	Codec     any          `toml:"codec"`
	Cache     cacheRaw     `toml:"cache"`
	DB        dbRaw        `toml:"db"`
	HTTPProxy httpProxyRaw `toml:"httpproxy"`
	Route     []routeRaw   `toml:"route"`
	Task      []taskRaw    `toml:"task"`
}

// specForbidden 是被 use 的文件禁止出现的键。
var specForbidden = []string{"use", "listen", "dial"}

// ParseService 解析一份端点契约（含 1 层 use 合并），不做默认值处理。
func ParseService(path string) (*RawService, error) {
	raw, err := decodeFile(path)
	if err != nil {
		return nil, err
	}
	if raw.Listen == "" && raw.Dial == "" {
		// 纯契约文件：由调用方决定是跳过还是报错。
		return nil, ErrNoEndpoint
	}
	if raw.Listen != "" && raw.Dial != "" {
		return nil, fmt.Errorf("[contract:endpoint] %s: listen 与 dial 不能同时出现 -> Hint: server 用 listen，client 用 dial", rel(path))
	}

	svc := &RawService{
		Source:    path,
		Dir:       filepath.Dir(path),
		Name:      raw.Name,
		Listen:    raw.Listen,
		Dial:      raw.Dial,
		Reconnect: raw.Reconnect,
		Timeout:   raw.Timeout,
		Lease:     raw.Lease,
		Order:     raw.Order,
		Proto:     raw.Proto,
		Cache:     raw.Cache,
		DB:        raw.DB,
		HTTPProxy: raw.HTTPProxy,
		Tasks:     raw.Task,
	}

	if raw.Use != "" {
		spec, err := parseSpec(filepath.Join(filepath.Dir(path), raw.Use))
		if err != nil {
			return nil, err
		}
		svc.UsedSpec = spec.Source
		// 标量以本地为准：先套 spec，再被本地值覆盖。
		if svc.Proto == "" {
			svc.Proto = spec.Proto
		}
		svc.CodecName, svc.CodecOpts = spec.CodecName, spec.CodecOpts
		svc.Routes = append(svc.Routes, spec.Routes...)
	}

	if raw.Codec != nil {
		svc.CodecName, svc.CodecOpts = parseCodec(path, raw.Codec)
	}
	if f, ok := svc.CodecOpts["file"].(string); ok && f != "" {
		if !filepath.IsAbs(f) {
			f = filepath.Join(filepath.Dir(path), f)
		}
		svc.CodecFile = f
	}
	for i, r := range raw.Route {
		svc.Routes = append(svc.Routes, toRawRoute(path, i, r))
	}
	return svc, nil
}

// ErrNoEndpoint 表示该 TOML 不含端点（纯契约文件）。
var ErrNoEndpoint = fmt.Errorf("[contract:endpoint] 该 TOML 不含 listen/dial")

// parseSpec 解析纯契约文件：禁止递归 use 与端点。
func parseSpec(path string) (*RawSpec, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("[contract:read] %s: %w", rel(path), err)
	}
	// 递归 use 必须在解析前判定，才能给出准确提示（而不是「未知键」）。
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if line == "use" || strings.HasPrefix(line, "use ") || strings.HasPrefix(line, "use=") {
			return nil, fmt.Errorf("[contract:use] %s: 被 use 的文件不得再声明 use（只支持 1 层继承）-> Hint: 把底层契约的 [[route]] 直接并入本文件", rel(path))
		}
	}

	raw, err := decodeFile(path)
	if err != nil {
		return nil, err
	}
	if raw.Listen != "" {
		return nil, fmt.Errorf("[contract:use] %s: 被 use 的文件不得声明 listen", rel(path))
	}
	if raw.Dial != "" {
		return nil, fmt.Errorf("[contract:use] %s: 被 use 的文件不得声明 dial", rel(path))
	}

	spec := &RawSpec{Source: path, Proto: raw.Proto}
	if raw.Codec != nil {
		spec.CodecName, spec.CodecOpts = parseCodec(path, raw.Codec)
	}
	for i, r := range raw.Route {
		spec.Routes = append(spec.Routes, toRawRoute(path, i, r))
	}
	return spec, nil
}

// decodeFile 严格解析一份 TOML：出现未定义的顶层键立即失败。
func decodeFile(path string) (*fileRaw, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("[contract:read] %s: %w", rel(path), err)
	}
	var raw fileRaw
	md, err := toml.Decode(string(data), &raw)
	if err != nil {
		return nil, fmt.Errorf("[contract:parse] %s: %w", rel(path), err)
	}
	var keys []string
	for _, k := range md.Undecoded() {
		name := k.String()
		// [codec] 的子键是驱动的自由参数。
		if name == "codec" || strings.HasPrefix(name, "codec.") {
			continue
		}
		if strings.HasPrefix(name, "route.") {
			return nil, fmt.Errorf("[contract:route] %s: 未知路由键 %q -> Hint: [[route]] 支持 from/req/resp/req_cmd/resp_cmd/kind/interval/interval_from/bind/bind_method/public/trigger",
				rel(path), name)
		}
		if strings.HasPrefix(name, "task.") {
			return nil, fmt.Errorf("[contract:task] %s: 未知任务键 %q -> Hint: [[task]] 支持 name/interval", rel(path), name)
		}
		keys = append(keys, name)
	}
	if len(keys) > 0 {
		sort.Strings(keys)
		return nil, fmt.Errorf("[contract:parse] %s: 未知顶层键 %v -> Hint: 可用键为 name/use/listen/dial/reconnect/timeout/lease/order/proto/codec/cache/db/httpproxy/route/task",
			rel(path), keys)
	}
	// 同一项新旧键不能同时声明，即使其中一个显式设为空值。
	for _, pair := range [][2]string{{"addr", "listen_addr"}, {"self_addr", "download_base_url"}, {"oss", "oss_origins"}} {
		if md.IsDefined("httpproxy", pair[0]) && md.IsDefined("httpproxy", pair[1]) {
			return nil, fmt.Errorf("[contract:httpproxy] %s: %s 与 %s 不能同时配置，请保留 %s", rel(path), pair[0], pair[1], pair[1])
		}
	}
	fp := &raw.HTTPProxy
	if fp.LegacyAddr != "" {
		fp.ListenAddr = fp.LegacyAddr
	}
	if fp.LegacySelfAddr != "" {
		fp.DownloadBaseURL = fp.LegacySelfAddr
	}
	if fp.LegacyOSS != nil {
		fp.OSSOrigins = fp.LegacyOSS
	}
	return &raw, nil
}

// parseCodec 解析 codec = "cmd16" 或 [codec] { type, ... }。
func parseCodec(path string, v any) (string, map[string]any) {
	switch t := v.(type) {
	case string:
		return t, nil
	case map[string]any:
		name, _ := t["type"].(string)
		opts := make(map[string]any, len(t))
		for k, val := range t {
			if k == "type" {
				continue
			}
			opts[k] = val
		}
		return name, opts
	}
	return fmt.Sprintf("%v", v), nil
}

// toRawRoute 转换单条路由（只做形态转换，不做语义校验）。
func toRawRoute(path string, i int, raw routeRaw) RawRoute {
	return RawRoute{
		From: raw.From,
		Cmd:  raw.Cmd, RespCmd: raw.RespCmd,
		Req: raw.Req, Resp: raw.Resp,
		Bind: raw.Bind, BindMethod: raw.BindMethod,
		Public: raw.Public, Trigger: raw.Trigger,
		Kind: raw.Kind, Interval: raw.Interval, IntervalFrom: raw.IntervalFrom,
		IntervalTask: raw.IntervalTask,
	}
}

// rel 返回相对当前目录的展示路径。
func rel(path string) string {
	if wd, err := os.Getwd(); err == nil {
		if r, err := filepath.Rel(wd, path); err == nil && !strings.HasPrefix(r, "..") {
			return r
		}
	}
	return path
}
