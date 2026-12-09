// Package launcher 是服务装配的「启动顺序层」：每个服务把 Run 注册进来，launcher 统一拉起。
//
// 生成的 app/boot/boot.go 只负责注册（RegisterAll），启动语义（谁先谁后、失败是否
// 拖垮整体、只起哪几个）集中在这里，避免散落在生成物里。
//
// 顺序规则（与生成物解耦，运行时也成立）：
//
//  1. 显式 Order（TOML 的 order = N）优先，越小越先；
//  2. 未写 Order 的排在显式之后，按角色：server 先、client 后；
//  3. 同角色按服务名。
//
// server 的 Run 会阻塞到 ctx 取消，所以顺序靠 Ready 通道保证：server 的
// assembly 监听成功后才关闭 Ready，app 等到它关闭再拉起下一个服务。
package launcher

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"time"
)

// Spec 是一个服务的启动声明。
type Spec struct {
	// Name 是服务名（= 目录名 = 包名）。
	Name string
	// Role 是 server 或 client。
	Role string
	// Order 是显式次序，越小越先；0 表示未指定（按角色 + 名字排）。
	Order int
	// Run 是服务启动函数，阻塞到 ctx 取消。
	Run func(ctx context.Context, logger *slog.Logger) error
	// Ready 在服务就绪后关闭；server 由 assembly.OnListen 触发，client 可为 nil。
	Ready <-chan struct{}
}

// registry 是已注册的服务，按注册顺序保存；排序在 Run 时算。
var registry []Spec

// Register 注册一个服务。同名重复注册直接 panic：生成物出错时越早暴露越好。
func Register(s Spec) {
	if s.Name == "" {
		panic("app: 注册的服务缺少 Name")
	}
	if s.Run == nil {
		panic("app: 服务 " + s.Name + " 缺少 Run")
	}
	for _, old := range registry {
		if old.Name == s.Name {
			panic("app: 服务 " + s.Name + " 重复注册 -> Hint: gen/boot/boot.go 的 RegisterAll 只应注册一次")
		}
	}
	registry = append(registry, s)
}

// Reset 清空注册表（仅用于测试）。
func Reset() { registry = nil }

// Specs 返回已注册服务的快照。
func Specs() []Spec {
	out := make([]Spec, len(registry))
	copy(out, registry)
	return out
}

// Options 是 Run 的可调项。
type Options struct {
	only         []string
	failFast     bool
	readyTimeout time.Duration
}

// Option 修改启动参数。
type Option func(*Options)

// Only 只启动指定服务；名字按注册名匹配，顺序仍按排序规则。
func Only(names ...string) Option {
	return func(o *Options) { o.only = append([]string(nil), names...) }
}

// FailFast 控制任一服务失败时是否退出整个进程，默认 true。
func FailFast(v bool) Option {
	return func(o *Options) { o.failFast = v }
}

// ReadyTimeout 是等待 server 就绪的上限，默认 5s。
func ReadyTimeout(d time.Duration) Option {
	return func(o *Options) { o.readyTimeout = d }
}

// Run 按顺序拉起选中的服务，直到 ctx 取消或某个服务失败（FailFast）。
func Run(ctx context.Context, logger *slog.Logger, opts ...Option) error {
	cfg := Options{failFast: true, readyTimeout: 5 * time.Second}
	for _, o := range opts {
		o(&cfg)
	}
	if logger == nil {
		logger = slog.Default()
	}

	ordered := sorted(registry)
	selected, err := pick(ordered, cfg.only)
	if err != nil {
		return err
	}
	if len(selected) == 0 {
		return fmt.Errorf("app: 没有可启动的服务 -> Hint: 检查 gen/boot/boot.go 的 RegisterAll")
	}

	names := make([]string, len(selected))
	for i, s := range selected {
		names[i] = s.Name
	}
	logger.Info("app start", "services", strings.Join(names, ","), "fail_fast", cfg.failFast)

	errCh := make(chan error, len(selected))
	running := 0
	fail := func(err error) error {
		if cfg.failFast {
			return err
		}
		logger.Error("service failed", "err", err)
		return nil
	}

	for _, s := range selected {
		s := s
		running++
		go func() {
			err := s.Run(ctx, logger)
			if err != nil {
				err = fmt.Errorf("service %s: %w", s.Name, err)
			}
			errCh <- err
		}()

		// server 先就绪，再起下一个：否则 client 会先拨号、告警一次再重连。
		if s.Role != "server" || s.Ready == nil {
			continue
		}
		select {
		case <-s.Ready:
		case err := <-errCh:
			running--
			if e := fail(err); e != nil {
				return e
			}
			if running == 0 {
				return nil
			}
		case <-time.After(cfg.readyTimeout):
			logger.Warn("service ready timeout", "service", s.Name, "timeout", cfg.readyTimeout)
		case <-ctx.Done():
			return nil
		}
	}

	for running > 0 {
		select {
		case err := <-errCh:
			running--
			if e := fail(err); e != nil {
				return e
			}
		case <-ctx.Done():
			return nil
		}
	}
	return nil
}

// MustRun 是 main 的极简入口：失败直接退出。
func MustRun(ctx context.Context, logger *slog.Logger, opts ...Option) {
	err := Run(ctx, logger, opts...)
	if err != nil {
		logger.Error("service failed", "err", err)
		os.Exit(1)
	}
}

// ServicesFromArgs 从命令行取 -services=a,b / --services a,b；没有则看 PRISM_SERVICES。
// 返回空切片表示「全起」。
func ServicesFromArgs(args []string) []string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		for _, flag := range []string{"-services=", "--services="} {
			if strings.HasPrefix(a, flag) {
				return split(a[len(flag):])
			}
		}
		if a == "-services" || a == "--services" {
			if i+1 < len(args) {
				return split(args[i+1])
			}
		}
	}
	return split(os.Getenv("PRISM_SERVICES"))
}

func split(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// sorted 按 Order → 角色 → 名字排序，不改动注册表。
func sorted(specs []Spec) []Spec {
	out := make([]Spec, len(specs))
	copy(out, specs)
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ka, kb := key(a.Order), key(b.Order); ka != kb {
			return ka < kb
		}
		if ra, rb := roleRank(a.Role), roleRank(b.Role); ra != rb {
			return ra < rb
		}
		return a.Name < b.Name
	})
	return out
}

// key 把「未指定」排到显式次序之后。
func key(order int) int {
	if order <= 0 {
		return 1 << 20
	}
	return order
}

func roleRank(role string) int {
	switch role {
	case "server":
		return 0
	case "client":
		return 1
	default:
		return 2
	}
}

// pick 按名字过滤；未知名字报错并列出可用服务。
func pick(specs []Spec, only []string) ([]Spec, error) {
	if len(only) == 0 {
		return specs, nil
	}
	byName := make(map[string]Spec, len(specs))
	names := make([]string, 0, len(specs))
	for _, s := range specs {
		byName[s.Name] = s
		names = append(names, s.Name)
	}
	var out []Spec
	for _, name := range only {
		s, ok := byName[name]
		if !ok {
			return nil, fmt.Errorf("app: 未知服务 %q -> Hint: 可用服务 %s", name, strings.Join(names, ", "))
		}
		out = append(out, s)
	}
	return out, nil
}
