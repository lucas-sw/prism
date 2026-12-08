package ir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Build 把原始契约归一化成不可变的 Project。
//
// 这是「决策」层：默认值、方向、时长、命令号范围、跨路由冲突全部在这里一次算完。
// 下游 Emitter 只读 Project，不再做任何推断。
func Build(root string) (*Project, error) {
	protoDir := filepath.Join(root, "proto")
	if _, err := os.Stat(protoDir); err != nil {
		return nil, fmt.Errorf("[ir:proto] 找不到 %s -> Hint: 在工程根执行 prism init", protoDir)
	}

	module, err := readModule(root)
	if err != nil {
		return nil, err
	}

	var files []string
	err = filepath.Walk(protoDir, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() || !strings.HasSuffix(path, ".toml") {
			return err
		}
		files = append(files, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(files)
	if len(files) == 0 {
		return nil, fmt.Errorf("[ir:proto] %s 下没有任何 .toml 契约", protoDir)
	}

	proj := &Project{Module: module}
	seenProto := map[string]bool{}
	for _, f := range files {
		raw, err := ParseService(f)
		if errors.Is(err, ErrNoEndpoint) {
			continue // 纯契约文件，只供 use
		}
		if err != nil {
			return nil, err
		}
		svc, err := normalize(raw)
		if err != nil {
			return nil, err
		}
		proj.Services = append(proj.Services, svc)
		if !seenProto[svc.Proto] {
			seenProto[svc.Proto] = true
			proj.Protos = append(proj.Protos, svc.Proto)
		}
	}
	if len(proj.Services) == 0 {
		return nil, fmt.Errorf("[ir:proto] %s 下没有含 listen/dial 的端点契约", protoDir)
	}

	if err := checkConflicts(proj); err != nil {
		return nil, err
	}
	sort.Slice(proj.Services, func(i, j int) bool { return proj.Services[i].Name < proj.Services[j].Name })
	sort.Strings(proj.Protos)
	return proj, nil
}

// normalize 把 RawService 归一化成 Service。
func normalize(raw *RawService) (Service, error) {
	name := raw.Name
	if name == "" {
		name = defaultName(raw.Source)
	}
	if !isIdent(name) {
		return Service{}, fmt.Errorf("[ir:name] %s: %q 不是合法 Go 包名 -> Hint: 只用小写字母、数字、下划线", rel(raw.Source), name)
	}

	listenOrDial := raw.Listen
	role := RoleServer
	if listenOrDial == "" {
		listenOrDial, role = raw.Dial, RoleClient
	}
	scheme, addr := splitScheme(listenOrDial)
	if addr == "" {
		return Service{}, fmt.Errorf("[ir:endpoint] %s: 端点缺少地址", rel(raw.Source))
	}
	switch scheme {
	case "tcp", "udp":
	default:
		return Service{}, fmt.Errorf("[ir:endpoint] %s: 不支持的 scheme %q -> Hint: tcp:// 或 udp://", rel(raw.Source), scheme)
	}

	protoPath := raw.Proto
	if protoPath == "" {
		stem := strings.TrimSuffix(filepath.Base(raw.Source), ".toml")
		protoPath = stem + ".proto"
	}
	if !filepath.IsAbs(protoPath) {
		protoPath = filepath.Join(raw.Dir, protoPath)
	}

	reconnect, err := parseDur(raw.Reconnect, 2*time.Second)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:endpoint] %s: reconnect: %w", rel(raw.Source), err)
	}
	timeout, err := parseDur(raw.Timeout, 5*time.Second)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:endpoint] %s: timeout: %w", rel(raw.Source), err)
	}

	codecName := raw.CodecName
	if codecName == "" {
		codecName = "cmd16"
	}

	if raw.Order < 0 {
		return Service{}, fmt.Errorf("[ir:order] %s: order 不能为负数 -> Hint: 越小越先，不写即按 server/client", rel(raw.Source))
	}

	svc := Service{
		Name:      name,
		Order:     raw.Order,
		Role:      role,
		Scheme:    scheme,
		Addr:      addr,
		Reconnect: reconnect,
		Timeout:   timeout,
		Proto:     protoPath,
		Codec:     CodecSpec{Type: codecName, Options: raw.CodecOpts},
	}

	// 服务级 cache / db：1 个 TOML = 1 个服务，天然按服务装配。
	cacheTTL, err := parseDur(raw.Cache.TTL, 0)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:cache] %s: %w", rel(raw.Source), err)
	}
	svc.Cache = CacheSpec{
		Enabled:    raw.Cache.Enabled,
		Shards:     raw.Cache.Shards,
		TTL:        cacheTTL,
		MaxEntries: raw.Cache.MaxEntries,
	}

	slow, err := parseDur(raw.DB.SlowThreshold, 200*time.Millisecond)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:db] %s: slow_threshold: %w", rel(raw.Source), err)
	}
	busy, err := parseDur(raw.DB.BusyTimeout, 5*time.Second)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:db] %s: busy_timeout: %w", rel(raw.Source), err)
	}
	dsn := raw.DB.DSN
	if dsn == "" && raw.DB.Enabled {
		dsn = "data/" + name + ".db"
	}
	svc.DB = DBRef{
		Enabled:       raw.DB.Enabled,
		DSN:           dsn,
		LogSQL:        raw.DB.LogSQL,
		SlowThreshold: slow,
		BusyTimeout:   busy,
		MaxReadConns:  raw.DB.MaxReadConns,
	}

	for i, r := range raw.Routes {
		route, err := normalizeRoute(raw.Source, i, r)
		if err != nil {
			return Service{}, err
		}
		svc.Routes = append(svc.Routes, route)
	}
	if len(svc.Routes) == 0 {
		return Service{}, fmt.Errorf("[ir:route] %s: 没有任何 [[route]]", rel(raw.Source))
	}
	if err := checkRoutes(raw.Source, svc); err != nil {
		return Service{}, err
	}
	return svc, nil
}

// normalizeRoute 归一化单条路由。
func normalizeRoute(path string, i int, raw RawRoute) (Route, error) {
	from := Role(raw.From)
	switch from {
	case RoleClient, RoleServer:
	default:
		return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 from = %q 非法 -> Hint: client 或 server", rel(path), i+1, raw.From)
	}
	if raw.Req == "" {
		return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条缺少 req", rel(path), i+1)
	}

	r := Route{
		From:       from,
		Req:        raw.Req,
		Resp:       raw.Resp,
		Bind:       raw.Bind,
		BindMethod: raw.BindMethod,
		Public:     raw.Public,
		Group:      strings.TrimSuffix(strings.TrimSpace(raw.Group), "/"),
	}
	// 方法名与报文名严格 1:1：LoginReq → Login，不接受自定义。
	r.Name = methodName(raw.Req)
	if raw.Cmd != nil {
		n, ok := toUint(raw.Cmd)
		if !ok {
			return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 req_cmd = %v 不是合法命令号 -> Hint: 写 0x01 或 1", rel(path), i+1, raw.Cmd)
		}
		r.Cmd, r.HasCmd = n, true
	}
	if raw.RespCmd != nil {
		n, ok := toUint(raw.RespCmd)
		if !ok {
			return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 resp_cmd = %v 不是合法命令号 -> Hint: 写 0x81 或 129", rel(path), i+1, raw.RespCmd)
		}
		r.RespCmd, r.HasResp = n, true
	}
	if r.Unary() && raw.RespCmd != nil {
		return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条声明了 resp_cmd 但省略了 resp -> Hint: 单向通知不写 resp_cmd", rel(path), i+1)
	}
	if raw.Trigger != nil {
		if raw.Trigger.LoginAfter != "" {
			d, err := time.ParseDuration(raw.Trigger.LoginAfter)
			if err != nil || d <= 0 {
				return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 trigger.login_after = %q 非法 -> Hint: 如 \"5s\"",
					rel(path), i+1, raw.Trigger.LoginAfter)
			}
			r.Trigger.LoginAfter = d
		}
		if raw.Trigger.Interval != "" {
			d, err := time.ParseDuration(raw.Trigger.Interval)
			if err != nil || d <= 0 {
				return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 trigger.interval = %q 非法 -> Hint: 如 \"10s\"",
					rel(path), i+1, raw.Trigger.Interval)
			}
			r.Trigger.Interval = d
		}
	}
	if r.Bind != "" && from != RoleClient {
		return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条声明了 bind 但 from = %q -> Hint: 登录绑定只能由 client 发起", rel(path), i+1, raw.From)
	}
	return r, nil
}

// checkRoutes 校验跨路由冲突（消息重复、方法名重复、命令号重复）。
func checkRoutes(path string, svc Service) error {
	seenReq := map[string]bool{}
	seenName := map[string]bool{}
	seenCmd := map[string]bool{}
	seenResp := map[string]bool{}

	for _, r := range svc.Routes {
		if seenReq[r.Req] {
			return fmt.Errorf("[ir:route] %s: 请求消息 %q 重复声明", rel(path), r.Req)
		}
		seenReq[r.Req] = true

		if seenName[r.Name] {
			return fmt.Errorf("[ir:route] %s: 路由方法名 %q 重复 -> Hint: 用 name = \"...\" 区分", rel(path), r.Name)
		}
		seenName[r.Name] = true

		if r.HasCmd {
			k := string(r.From) + ":" + fmt.Sprint(r.Cmd)
			if seenCmd[k] {
				return fmt.Errorf("[ir:route] %s: (from=%s, req_cmd=0x%02X) 重复", rel(path), r.From, r.Cmd)
			}
			seenCmd[k] = true
		}
		if r.HasResp {
			k := fmt.Sprint(r.RespCmd)
			if seenResp[k] {
				return fmt.Errorf("[ir:route] %s: resp_cmd 0x%02X 重复", rel(path), r.RespCmd)
			}
			seenResp[k] = true
		}
	}

	// 模型 × 属性矩阵：不同业务模型可选的键不同，配错立刻报错。
	for i, r := range svc.Routes {
		if err := checkModelOptions(path, i, r, svc.Role); err != nil {
			return err
		}
	}
	return nil
}

// checkModelOptions 按业务模型校验可选属性。
//
// 业务模型由「谁发起」× 「要不要回」决定，属性可用性如下：
//
//	模型         req  req_cmd  resp  resp_cmd  trigger  bind
//	send-recv     ✓     ✓       ✓      ✓          ✓      ✓
//	send-only     ✓     ✓       ✗      ✗          ✓      ✓
//	recv-send     ✓     ✓       ✓      ✓          ✗      ✓
//	recv-only     ✓     ✓       ✗      ✗          ✗      ✓
//
// 说明：
//   - trigger（login_after / interval）只对「本端发起」有意义，接收端挂了永远不会触发；
//   - bind 两端都用（发送端据此把运行时身份写进该字段、接收端按它登记）。
func checkModelOptions(path string, i int, r Route, role Role) error {
	m := r.Model(role)
	where := fmt.Sprintf("[ir:route] %s: 第 %d 条(%s) 是 %s", rel(path), i+1, r.Name, m)

	if r.Trigger.Enabled() && m != ModelSendRecv && m != ModelSendOnly {
		return fmt.Errorf("%s，但 trigger 只能挂在发起端（send-recv / send-only）"+
			" -> Hint: 接收端不会主动发送；发送时机请写在发起端的契约里", where)
	}
	if r.Trigger.Enabled() && r.From != role {
		return fmt.Errorf("%s，由 %s 发起而本端角色是 %s -> Hint: trigger 必须写在本端发起的路由上",
			where, r.From, role)
	}
	if r.Public && r.From == role {
		return fmt.Errorf("%s，但 public 只能标在本端接收的路由上"+
			" -> Hint: public 表示「其他服务可调用我的业务」，发起端路由没有可调用的处理方法", where)
	}
	if r.Resp == "" && r.HasResp {
		return fmt.Errorf("%s，声明了 resp_cmd 却没有 resp -> Hint: 单向通知不放回包", where)
	}
	return nil
}

// methodName 由报文名推导方法名：去掉 Req 后缀，其余原样。
//
// 这是「方法名与报文名 1:1」的唯一实现，不允许契约覆盖。
func methodName(req string) string {
	return strings.TrimSuffix(req, "Req")
}

// checkConflicts 校验工程级冲突：同 scheme + 同地址只能有一个 server。
func checkConflicts(proj *Project) error {
	seen := map[string]string{}
	names := map[string]bool{}
	for _, svc := range proj.Services {
		if names[svc.Name] {
			return fmt.Errorf("[ir:conflict] 服务名 %q 重复", svc.Name)
		}
		names[svc.Name] = true

		if svc.Role != RoleServer {
			continue
		}
		key := svc.Scheme + "://" + svc.Addr
		if prev, dup := seen[key]; dup {
			return fmt.Errorf("[ir:conflict] %s 与 %s 都监听 %s -> Hint: 一个进程内同协议同地址只能有一个 server", prev, svc.Name, key)
		}
		seen[key] = svc.Name
	}
	return nil
}

// readModule 读取 go.mod 的 module 行。
func readModule(root string) (string, error) {
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		return "", fmt.Errorf("[ir:module] 读取 go.mod 失败: %w -> Hint: 在工程根执行 prism init", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "module ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "module ")), nil
		}
	}
	return "", fmt.Errorf("[ir:module] go.mod 缺少 module 声明")
}

// defaultName 由文件名推导服务名：device.server.toml → device_server。
func defaultName(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), ".toml")
	base = strings.ReplaceAll(base, "-", "_")
	return strings.ReplaceAll(base, ".", "_")
}

// splitScheme 拆分 scheme://addr，缺省 tcp。
func splitScheme(raw string) (string, string) {
	if i := strings.Index(raw, "://"); i > 0 {
		return strings.ToLower(raw[:i]), raw[i+3:]
	}
	return "tcp", raw
}

// parseDur 解析时长字符串，空串用默认值。
func parseDur(s string, def time.Duration) (time.Duration, error) {
	if s == "" {
		return def, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, fmt.Errorf("%q 不是合法时长: %w", s, err)
	}
	return d, nil
}

// toUint 把 TOML 数值转成无符号整数。
func toUint(v any) (uint32, bool) {
	switch n := v.(type) {
	case string:
	case int64:
		if n < 0 || n > 0xFFFFFFFF {
			return 0, false
		}
		return uint32(n), true
	case int:
		if n < 0 {
			return 0, false
		}
		return uint32(n), true
	case float64:
		if n < 0 || n != float64(uint32(n)) {
			return 0, false
		}
		return uint32(n), true
	}
	return 0, false
}

// isIdent 判断是否是合法 Go 标识符。
func isIdent(s string) bool {
	if s == "" || s == "_" {
		return false
	}
	for i, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r == '_':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		default:
			return false
		}
	}
	return true
}
