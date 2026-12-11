package ir

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lucas-sw/prism/internal/generate/sqlmodel"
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

	proj := &Project{Module: module, Root: root, SQL: map[string][]sqlmodel.Table{}}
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

	// 扫描每个服务契约同目录下的 *.sql，生成 model 包。
	for i := range proj.Services {
		dir := proj.Services[i].ProtoDir
		tables, err := sqlmodel.ParseDir(dir)
		if err != nil {
			return nil, fmt.Errorf("[ir:sql] %s: %w", rel(dir), err)
		}
		if len(tables) > 0 {
			proj.SQL[proj.Services[i].Name] = tables
		}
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
	lease, err := parseDur(raw.Lease, 0)
	if err != nil || lease < 0 {
		return Service{}, fmt.Errorf("[ir:endpoint] %s: lease 必须是非负时长（如 90s）", rel(raw.Source))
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
		Lease:     lease,
		Proto:     protoPath,
		ProtoDir:  filepath.Dir(protoPath),
		Codec:     CodecSpec{Type: codecName, Options: raw.CodecOpts, Custom: raw.CodecFile},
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
	if err := resolveKinds(raw.Source, &svc); err != nil {
		return Service{}, err
	}
	svc.HTTPProxy = HTTPProxySpec{
		Enabled:   raw.HTTPProxy.Enabled,
		Addr:      raw.HTTPProxy.Addr,
		SelfAddr:  raw.HTTPProxy.SelfAddr,
		OSS:       raw.HTTPProxy.OSS,
		USBDir:    raw.HTTPProxy.USBDir,
		CacheDir:  raw.HTTPProxy.CacheDir,
		MaxSizeMB: raw.HTTPProxy.MaxSizeMB,
		OSSAK:     raw.HTTPProxy.OSSAK,
		OSSSK:     raw.HTTPProxy.OSSSK,
	}
	if svc.HTTPProxy.Enabled {
		if svc.HTTPProxy.Addr == "" {
			svc.HTTPProxy.Addr = ":8080"
		}
		if svc.HTTPProxy.CacheDir == "" {
			svc.HTTPProxy.CacheDir = "/tools/repos"
		}
		if svc.HTTPProxy.MaxSizeMB <= 0 {
			svc.HTTPProxy.MaxSizeMB = 4096
		}
		if (svc.HTTPProxy.OSSAK == "") != (svc.HTTPProxy.OSSSK == "") {
			return Service{}, fmt.Errorf("[ir:httpproxy] %s: oss_ak 与 oss_sk 必须成对配置 -> Hint: 不需要签名就去掉两者", rel(raw.Source))
		}
		if svc.HTTPProxy.OSS != "" && svc.HTTPProxy.OSSAK != "" {
			u, err := url.Parse(svc.HTTPProxy.OSS)
			if err != nil || u.Host == "" {
				return Service{}, fmt.Errorf("[ir:httpproxy] %s: oss 必须是 https://<bucket>.<endpoint> 形式", rel(raw.Source))
			}
			host := u.Hostname()
			parts := strings.SplitN(host, ".", 2)
			if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
				return Service{}, fmt.Errorf("[ir:httpproxy] %s: 无法从 oss=%q 解析 bucket/endpoint", rel(raw.Source), svc.HTTPProxy.OSS)
			}
			svc.HTTPProxy.OSSBucket = parts[0]
			svc.HTTPProxy.OSSEndpoint = parts[1]
		}
	}

	for i, t := range raw.Tasks {
		task, err := normalizeTask(raw.Source, i, t)
		if err != nil {
			return Service{}, err
		}
		svc.Tasks = append(svc.Tasks, task)
	}
	// 先定型登录路由（checkBindRules 会把客户端 bind 推导成 once），
	// 再解析 interval_task——否则登录路由此时还是「无 kind」，会被跳过。
	if err := checkBindRules(raw.Source, &svc); err != nil {
		return Service{}, err
	}
	if err := resolveIntervalTasks(raw.Source, &svc); err != nil {
		return Service{}, err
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
		Bind:       normalizeBind(raw.Bind),
		BindMethod: raw.BindMethod,
		Public:     raw.Public,
		Kind:       Kind(strings.TrimSpace(raw.Kind)),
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
	if raw.Interval != "" {
		d, err := time.ParseDuration(raw.Interval)
		if err != nil || d <= 0 {
			return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条 interval = %q 非法 -> Hint: 如 \"10s\"", rel(path), i+1, raw.Interval)
		}
		r.Interval = d
	}
	r.IntervalFrom = strings.TrimSpace(raw.IntervalFrom)
	r.IntervalTask = strings.TrimSpace(raw.IntervalTask)

	if r.Bind != "" && from != RoleClient {
		return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条声明了 bind 但 from = %q -> Hint: 登录绑定只能由 client 发起", rel(path), i+1, raw.From)
	}
	// bind_method 是身份的业务校验规则：必须与 bind 同现，且必须是已知规则。
	// 拼错规则名必须在这里挡下——放行等于「写了防呆但在线上毫无作用」。
	if rule := strings.TrimSpace(raw.BindMethod); rule != "" {
		if r.Bind == "" {
			return Route{}, fmt.Errorf("[ir:route] %s: 第 %d 条声明了 bind_method 但缺少 bind -> Hint: bind_method 是 bind 字段的校验规则",
				rel(path), i+1)
		}
		name, err := ResolveBindRule(rule)
		if err != nil {
			return Route{}, fmt.Errorf("%s: 第 %d 条: %w", rel(path), i+1, err)
		}
		r.BindMethod = name
	}
	return r, nil
}

// checkRoutes 校验跨路由冲突（消息重复、方法名重复、命令号重复）。
