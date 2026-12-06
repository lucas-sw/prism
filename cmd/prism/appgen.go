package main

import (
	"fmt"
	"strings"
)

// renderAppRun 生成 internal/app/run.go：唯一同时 import p 与 apps/* 的装配器。
func renderAppRun(proj *Project, apiSet map[string]bool) string {
	services := sortedServices(proj)
	var b strings.Builder
	b.WriteString(generatedMark)
	b.WriteString("\n\npackage app\n\nimport (\n")
	b.WriteString("\t\"context\"\n\t\"errors\"\n\t\"fmt\"\n\t\"log/slog\"\n\t\"os\"\n\t\"os/signal\"\n\t\"sync\"\n\t\"syscall\"\n\t\"time\"\n\n")
	b.WriteString("\t\"github.com/BurntSushi/toml\"\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/assembly\"\n")
	if hasCache(proj) {
		b.WriteString("\t\"github.com/lucas-sw/prism/pkg/cache\"\n")
	}
	fmt.Fprintf(&b, "\n\t%q\n", proj.Module+"/internal/p")
	for _, pr := range proj.Protos {
		fmt.Fprintf(&b, "\t%s %q\n", pr.PkgName, proj.Module+"/apps/"+pr.Name+"/proto")
	}
	for _, s := range services {
		fmt.Fprintf(&b, "\tsvc%s %q\n", goExported(s.Name), proj.Module+"/apps/"+s.Name)
	}
	b.WriteString(")\n\n")

	b.WriteString(`// Option 允许 main.go 注入自定义行为。
type Option func(*runOptions)

type runOptions struct {
	logger     *slog.Logger
	configPath string
}

// WithLogger 注入自定义日志器。
func WithLogger(l *slog.Logger) Option { return func(o *runOptions) { o.logger = l } }

// WithConfigPath 指定运行期配置文件路径。
func WithConfigPath(p string) Option { return func(o *runOptions) { o.configPath = p } }

// fileConfig 是 prism.toml 的解析结构。
type fileConfig struct {
	Log      struct{ Level string ` + "`toml:\"level\"`" + ` }                 ` + "`toml:\"log\"`" + `
	Services map[string]serviceConfig ` + "`toml:\"services\"`" + `
}

type serviceConfig struct {
	Listen      string ` + "`toml:\"listen\"`" + `
	Dial        string ` + "`toml:\"dial\"`" + `
	ClientID    string ` + "`toml:\"client_id\"`" + `
	Reconnect   string ` + "`toml:\"reconnect\"`" + `
	Timeout     int    ` + "`toml:\"timeout\"`" + `
	Cache       string ` + "`toml:\"cache\"`" + `
	CacheMax    int    ` + "`toml:\"cache_max\"`" + `
	CacheShards int    ` + "`toml:\"cache_shards\"`" + `
}

// loadConfig 读取 prism.toml。
func loadConfig(path string) (fileConfig, error) {
	var cfg fileConfig
	data, err := os.ReadFile(path)
	if err != nil {
		return cfg, fmt.Errorf("read %s: %w", path, err)
	}
	if _, err := toml.Decode(string(data), &cfg); err != nil {
		return cfg, fmt.Errorf("parse %s: %w", path, err)
	}
	return cfg, nil
}

// buildConfig 由文件配置生成单服务的运行期配置。
func buildConfig(cfg fileConfig, name, role string) assembly.Config {
	sc := cfg.Services[name]
	addr := sc.Listen
	if role == "client" {
		addr = sc.Dial
	}
	timeout := sc.Timeout
	if timeout <= 0 {
		timeout = 5
	}
	reconnect := sc.Reconnect
	if reconnect == "" {
		reconnect = "1s"
	}
	reconnectEvery := time.Duration(0)
	if d, err := time.ParseDuration(reconnect); err == nil && d > 0 {
		reconnectEvery = d
	}
	return assembly.Config{
		Service: assembly.ServiceConfig{
			Name: name, Role: role, Addr: addr, ClientID: sc.ClientID,
			Reconnect: reconnect, ReconnectEvery: reconnectEvery,
		},
		// 分帧方式由协议描述符（Protocol.Framing）决定，配置不写死
		Protocol: assembly.ProtocolConfig{Timeout: timeout},
		Log:      assembly.LogConfig{Level: cfg.Log.Level},
	}
}

// Run 按 5 步装配全部服务，直到 ctx 取消或致命错误。
func Run(ctx context.Context, opts ...Option) error {
	o := runOptions{configPath: "prism.toml"}
	for _, fn := range opts {
		fn(&o)
	}
	// ① 加载配置
	cfg, err := loadConfig(o.configPath)
	if err != nil {
		return err
	}
	// 显式注入的 logger 优先；只有未注入时才按配置构造默认 logger
	logger := o.logger
	if logger == nil {
		level := slog.LevelInfo
		if cfg.Log.Level != "" {
			level = parseLevel(cfg.Log.Level)
		}
		logger = assembly.NewLogger(assembly.LogOptions{Level: level})
	}

	ctx, cancel := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer cancel()

	// ② 构建运行时与业务实例（此时不监听、不拨号）
	var (
		handles = p.Options{Log: logger}
		runs    []serviceRun
	)
`)

	for _, s := range services {
		renderServiceAssembly(&b, proj, s, apiSet)
	}

	b.WriteString(`
	// ③ 冻结全局门面
	if err := p.Init(handles); err != nil {
		return fmt.Errorf("p init: %w", err)
	}
	defer func() { _ = p.Close() }()

	// ④ OnStart + 注册入站处理
	for _, r := range runs {
		if err := r.onStart(ctx); err != nil {
			return fmt.Errorf("%s OnStart: %w", r.name, err)
		}
		if err := r.runtime.RegisterHandlers(r.handlers); err != nil {
			return fmt.Errorf("%s register handlers: %w", r.name, err)
		}
	}

	// ⑤ 启动：先同步启动全部 server（监听就绪），再并发启动 client 拨号，
	// 避免客户端早于服务端拨号导致首次连接失败。
	var wg sync.WaitGroup
	for _, r := range runs {
		if !r.fatal {
			continue
		}
		if err := r.runtime.Start(ctx); err != nil {
			return fmt.Errorf("%s start: %w", r.name, err)
		}
	}
	for _, r := range runs {
		if r.fatal {
			continue
		}
		r := r
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := r.runtime.Start(ctx); err != nil {
				logger.Warn("client start failed, will retry", "service", r.name, "err", err)
			}
		}()
	}

	<-ctx.Done()
	var runErr error

	// 停止：先关运行时，再 OnStop，最后 p.Close（defer）
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shutdownCancel()
	for _, r := range runs {
		_ = r.runtime.Shutdown(shutdownCtx)
	}
	wg.Wait()
	for _, r := range runs {
		if err := r.onStop(shutdownCtx); err != nil {
			logger.Warn("OnStop failed", "service", r.name, "err", err)
		}
	}
	if runErr != nil {
		return runErr
	}
	return nil
}

// MustRun 是 main 的极简入口，失败直接退出。
func MustRun(ctx context.Context, opts ...Option) {
	if err := Run(ctx, opts...); err != nil && !errors.Is(err, context.Canceled) {
		fmt.Fprintln(os.Stderr, "prism:", err)
		os.Exit(1)
	}
}

// serviceRun 是单个服务的装配产物。
type serviceRun struct {
	name    string
	runtime *assembly.Runtime
	handlers map[uint32]interaction.Handler
	onStart func(context.Context) error
	onStop  func(context.Context) error
	fatal   bool
}

// parseCacheTTL 解析缓存默认过期时间，空值或 0 表示永不过期。
func parseCacheTTL(v string) time.Duration {
	if v == "" || v == "0" {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0
	}
	return d
}

func parseLevel(v string) slog.Level {
	switch v {
	case "debug":
		return slog.LevelDebug
	case "warn":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	}
	return slog.LevelInfo
}
`)
	// 补 interaction import（serviceRun 用到）
	content := b.String()
	content = strings.Replace(content,
		"\t\"github.com/lucas-sw/prism/pkg/cache\"\n",
		"\t\"github.com/lucas-sw/prism/pkg/cache\"\n\t\"github.com/lucas-sw/prism/pkg/interaction\"\n", 1)
	if !hasCache(proj) {
		content = strings.Replace(content,
			"\t\"github.com/lucas-sw/prism/pkg/assembly\"\n",
			"\t\"github.com/lucas-sw/prism/pkg/assembly\"\n\t\"github.com/lucas-sw/prism/pkg/interaction\"\n", 1)
	}
	return content
}

// renderServiceAssembly 为单个服务生成构建代码。
func renderServiceAssembly(b *strings.Builder, proj *Project, s Service, apiSet map[string]bool) {
	spec, _ := proj.ProtoByName(s.Proto)
	varName := "r" + goExported(s.Name)
	apiRef := spec.PkgName
	newSvc := apiRef + ".NewServerService"
	connExpr := varName + "RT.PeerConn"
	loginFields := fmt.Sprintf("\t\tLoginCmd:  %s.LoginCmd,\n\t\tLoginKey:  %s.BindKey,\n", apiRef, apiRef)
	if s.Role == "client" {
		newSvc = apiRef + ".NewClientService"
		connExpr = varName + "RT.ClientConn(), " + varName + "RT.Egress()"
		loginFields = ""
	}
	outArgs := connExpr
	if s.Role == "server" {
		outArgs = varName + "RT.PeerConn, " + varName + "RT.Egress()"
	}

	fmt.Fprintf(b, "\n\t// --- %s (%s) ---\n", s.Name, s.Role)
	fmt.Fprintf(b, "\t%sRT, err := assembly.Build(buildConfig(cfg, %q, %q), assembly.Blueprint{\n", varName, s.Name, s.Role)
	fmt.Fprintf(b, "\t\tProtocol:  %s.Protocol{},\n\t\tSetupPeer: %s.RegisterSeq,\n", apiRef, apiRef)
	b.WriteString(loginFields)
	fmt.Fprintf(b, "\t\tLogger:    logger,\n\t})\n")
	fmt.Fprintf(b, "\tif err != nil {\n\t\treturn fmt.Errorf(\"build %s: %%w\", err)\n\t}\n", s.Name)
	fmt.Fprintf(b, "\t%sOut := %s(%s)\n", varName, newSvc, outArgs)
	fmt.Fprintf(b, "\t%sInst := svc%s.New(%sOut)\n", varName, goExported(s.Name), varName)

	if s.Cache {
		fmt.Fprintf(b, "\t%sCache := cache.New(\n", varName)
		fmt.Fprintf(b, "\t\tcache.WithShards(cfg.Services[%q].CacheShards),\n", s.Name)
		fmt.Fprintf(b, "\t\tcache.WithMaxEntries(cfg.Services[%q].CacheMax),\n", s.Name)
		fmt.Fprintf(b, "\t\tcache.WithTTL(parseCacheTTL(cfg.Services[%q].Cache)),\n", s.Name)
		b.WriteString("\t)\n")
		if apiSet[s.Name] {
			fmt.Fprintf(b, "\thandles.%s = &p.%s{Out: %sOut, Cache: %sCache, API: %sInst}\n", goExported(s.Name), s.HandleType(), varName, varName, varName)
		} else {
			fmt.Fprintf(b, "\thandles.%s = &p.%s{Out: %sOut, Cache: %sCache}\n", goExported(s.Name), s.HandleType(), varName, varName)
		}
	} else {
		if apiSet[s.Name] {
			fmt.Fprintf(b, "\thandles.%s = &p.%s{Out: %sOut, API: %sInst}\n", goExported(s.Name), s.HandleType(), varName, varName)
		} else {
			fmt.Fprintf(b, "\thandles.%s = &p.%s{Out: %sOut}\n", goExported(s.Name), s.HandleType(), varName)
		}
	}

	fatal := "false"
	if s.Role == "server" {
		fatal = "true"
	}
	fmt.Fprintf(b, "\truns = append(runs, serviceRun{\n\t\tname: %q, runtime: %sRT, handlers: %sInst.Handlers(),\n", s.Name, varName, varName)
	b.WriteString("\t\tonStart: func(c context.Context) error { return " + varName + "Inst.OnStart(c) },\n")
	b.WriteString("\t\tonStop: func(c context.Context) error { return " + varName + "Inst.OnStop(c) },\n")
	fmt.Fprintf(b, "\t\tfatal: %s,\n\t})\n", fatal)
}
