package ir

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lucas-sw/prism/internal/gen/sqlmodel"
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
	fpDur, err := parseDur(raw.FileProxy.DownloadTimeout, 10*time.Minute)
	if err != nil {
		return Service{}, fmt.Errorf("[ir:fileproxy] %s: download_timeout: %w", rel(raw.Source), err)
	}
	svc.FileProxy = FileProxySpec{
		Enabled:          raw.FileProxy.Enabled,
		Addr:             raw.FileProxy.Addr,
		SelfAddr:         raw.FileProxy.SelfAddr,
		OSS:              raw.FileProxy.OSS,
		USBDir:           raw.FileProxy.USBDir,
		CacheDir:         raw.FileProxy.CacheDir,
		MaxSizeMB:        raw.FileProxy.MaxSizeMB,
		MaxConcurrent:    raw.FileProxy.MaxConcurrent,
		DownloadTimeout:  fpDur,
		OSSAK:            raw.FileProxy.OSSAK,
		OSSSK:            raw.FileProxy.OSSSK,
		OSSSign:          raw.FileProxy.OSSSign,
		OSSRegion:        raw.FileProxy.OSSRegion,
		OSSTLSCA:         raw.FileProxy.OSSTLSCA,
		OSSTLSClientCert: raw.FileProxy.OSSTLSClientCert,
		OSSTLSClientKey:  raw.FileProxy.OSSTLSClientKey,
	}
	if svc.FileProxy.Enabled {
		if svc.FileProxy.Addr == "" {
			svc.FileProxy.Addr = ":8080"
		}
		if svc.FileProxy.CacheDir == "" {
			svc.FileProxy.CacheDir = "/tools/repos"
		}
		if svc.FileProxy.MaxSizeMB <= 0 {
			svc.FileProxy.MaxSizeMB = 4096
		}
		if svc.FileProxy.MaxConcurrent <= 0 {
			svc.FileProxy.MaxConcurrent = 8
		}
		if (svc.FileProxy.OSSAK == "") != (svc.FileProxy.OSSSK == "") {
			return Service{}, fmt.Errorf("[ir:fileproxy] %s: oss_ak 与 oss_sk 必须成对配置 -> Hint: 不需要签名就去掉两者", rel(raw.Source))
		}
		if (svc.FileProxy.OSSTLSClientCert == "") != (svc.FileProxy.OSSTLSClientKey == "") {
			return Service{}, fmt.Errorf("[ir:fileproxy] %s: oss_tls_cert 与 oss_tls_key 必须成对配置", rel(raw.Source))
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

	// 本地任务不能和路由方法重名：两者都会生成同名方法。
	for _, t := range svc.Tasks {
		if seenName[t.Name] {
			return fmt.Errorf("[ir:task] %s: 任务名 %q 与已有路由方法重名", rel(path), t.Name)
		}
		seenName[t.Name] = true
	}
	return nil
}

// checkModelOptions 按处理器形态校验可选属性。
//
//	kind       方向      resp   interval  interval_from  bind
//	handle     入站       ✓       ✗          ✗            ✓
//	notify     入站       ✗       ✗          ✗            ✓
//	once       出站      任意     ✗          ✗            ✓
//	periodic   出站      任意     ✓          ✓(需 resp)    ✓
func checkModelOptions(path string, i int, r Route, role Role) error {
	where := fmt.Sprintf("[ir:route] %s: 第 %d 条(%s)", rel(path), i+1, r.Name)
	incoming := r.Incoming(role)

	switch r.Kind {
	case KindHandle:
		if !incoming {
			return fmt.Errorf("%s: kind = handle 只能写在本端接收的路由上 -> Hint: handle 表示「收到报文并回包」", where)
		}
		if r.Resp == "" {
			return fmt.Errorf("%s: kind = handle 需要 resp -> Hint: 只收不回请用 kind = notify", where)
		}
	case KindNotify:
		if !incoming {
			return fmt.Errorf("%s: kind = notify 只能写在本端接收的路由上", where)
		}
		if r.Resp != "" {
			return fmt.Errorf("%s: kind = notify 不能声明 resp -> Hint: 要回包请用 kind = handle", where)
		}
	case KindOnce, KindPeriodic, KindEmit:
		if incoming {
			return fmt.Errorf("%s: kind = %s 只能写在本端发起的路由上 -> Hint: 接收端由对端报文驱动", where, r.Kind)
		}
		if r.Kind == KindPeriodic && r.Interval <= 0 {
			return fmt.Errorf("%s: kind = periodic 需要 interval -> Hint: interval = \"4s\"", where)
		}
		if r.Kind == KindEmit && r.Interval > 0 {
			return fmt.Errorf("%s: kind = emit 不能声明 interval -> Hint: 周期发送请用 kind = periodic", where)
		}
		if r.Kind == KindOnce && r.Interval > 0 {
			return fmt.Errorf("%s: kind = once 不能声明 interval -> Hint: 周期发送请用 kind = periodic", where)
		}
	default:
		return fmt.Errorf("%s: 未知 kind %q -> Hint: handle / notify / once / periodic / emit", where, r.Kind)
	}

	if err := checkIntervalTaskPair(r); err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	if r.IntervalFrom != "" {
		if role != RoleClient {
			return fmt.Errorf("%s: interval_from 只能用在客户端 -> Hint: 服务端的周期任务不归属于单台设备", where)
		}
		if r.Resp == "" {
			return fmt.Errorf("%s: interval_from 需要应答报文（resp）才能读取新周期", where)
		}
	}
	// public 表示「其他模块可经 app.<Svc> 调用」：
	//   - 入站路由：暴露处理能力；
	//   - emit 路由：暴露发送能力（由业务手动推送，天然没有接收冲突）。
	if r.Public && !incoming && r.Kind != KindEmit {
		return fmt.Errorf("%s: public 只能标在本端接收或 kind = emit 的路由上 -> Hint: 本端发起的周期/一次性任务不对外暴露", where)
	}
	if r.Resp == "" && r.HasResp {
		return fmt.Errorf("%s: 声明了 resp_cmd 却没有 resp -> Hint: 单向通知不放回包", where)
	}
	return nil
}

// resolveKinds 为未写 kind 的路由补默认值，并统一校验。
//
// 兼容旧契约：没有 kind 时按方向与 resp 推导；
// 旧写法 [route.trigger] 里的 interval / login_after 也映射成 kind。
func resolveKinds(path string, svc *Service) error {
	for i := range svc.Routes {
		r := &svc.Routes[i]
		if r.Trigger.Enabled() && r.Incoming(svc.Role) {
			return fmt.Errorf("[ir:route] %s: 第 %d 条(%s) 由对端发起，trigger 永远不会触发 -> Hint: 发送时机只能写在本端发起的路由上",
				rel(path), i+1, r.Name)
		}
		if r.Kind == KindNone {
			switch {
			case r.Outgoing(svc.Role) && r.Interval > 0:
				r.Kind = KindPeriodic
			case r.Outgoing(svc.Role) && r.Trigger.Interval > 0:
				r.Kind, r.Interval = KindPeriodic, r.Trigger.Interval
			case r.Outgoing(svc.Role) && r.Trigger.LoginAfter > 0:
				r.Kind = KindOnce
			case r.Incoming(svc.Role) && r.Resp != "":
				r.Kind = KindHandle
			case r.Incoming(svc.Role):
				r.Kind = KindNotify
			}
		}
		if r.Kind == KindNone {
			continue // 本端发起但没声明 kind：保持旧行为，不生成方法
		}
		if err := checkModelOptions(path, i, *r, svc.Role); err != nil {
			return err
		}
	}
	return nil
}

// normalizeTask 归一化一条本地周期任务。
func normalizeTask(path string, i int, raw taskRaw) (LocalTask, error) {
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条缺少 name", rel(path), i+1)
	}
	if !isIdent(name) {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条 name = %q 不是合法 Go 标识符 -> Hint: 用 CleanCache 这类驼峰名", rel(path), i+1, name)
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw.Interval))
	if err != nil || d <= 0 {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条 interval 非法 -> Hint: 如 \"10m\"", rel(path), i+1)
	}
	return LocalTask{Name: name, Interval: d}, nil
}

// normalizeBind 把契约里的 bind 统一成 proto 的 snake_case 写法。
//
// proto 里字段写 terminalId，契约里写 terminal_id 或 terminalId 都应生效；
// 统一成一种形式后，字段查找与错误提示才不会「看起来有却找不到」。
func normalizeBind(b string) string {
	return Snake(strings.TrimSpace(b))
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
