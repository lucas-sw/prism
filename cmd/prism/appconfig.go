package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// 本文件实现「config/ 目录多 TOML」的解析与校验。
//
// 约定：
//   - 每份 TOML 描述一个 app（服务）；
//   - 同一份 .proto 可被多份 TOML 复用（server 端 + client 端）；
//   - 类型一律取 TOML 内的 type 字段，不靠文件名推断。
//
// 全部校验在写文件前完成，任何一项失败都不产生副作用。

// appSpec 是一份 TOML 契约解析后的结果。
type appSpec struct {
	Source  string   // TOML 文件绝对路径，用于报错定位
	Proto   string   // proto 绝对路径（已按 TOML 所在目录解析）
	App     string   // 输出目录名 apps/<app>
	Type    string   // server | client
	Port    int      // 监听/拨号端口
	Target  string   // client 连接的 server app 名
	Depends []string // 依赖的其他 app 名
	Groups  []string // [[group]] name 列表
}

// appConfigFile 是 TOML 的解析结构。
type appConfigFile struct {
	Proto   string   `toml:"proto"`
	App     string   `toml:"app"`
	Type    string   `toml:"type"`
	Port    int      `toml:"port"`
	Target  string   `toml:"target"`
	Depends []string `toml:"depends"`
	Group   []struct {
		Name string `toml:"name"`
	} `toml:"group"`
}

// loadAppSpecs 读取 config 目录下全部 *.toml 并解析为 appSpec。
func loadAppSpecs(configDir string) ([]appSpec, error) {
	entries, err := os.ReadDir(configDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("[config:read] 读取 %s 失败: %w", configDir, err)
	}

	var specs []appSpec
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".toml") {
			continue
		}
		path := filepath.Join(configDir, e.Name())
		spec, err := loadAppSpec(path)
		if err != nil {
			return nil, err
		}
		specs = append(specs, spec)
	}
	sort.Slice(specs, func(i, j int) bool { return specs[i].App < specs[j].App })
	return specs, nil
}

// loadAppSpec 解析单份 TOML。
func loadAppSpec(path string) (appSpec, error) {
	var f appConfigFile
	md, err := toml.DecodeFile(path, &f)
	if err != nil {
		return appSpec{}, fmt.Errorf("[config:parse] %s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, 0, len(und))
		for _, k := range und {
			keys = append(keys, k.String())
		}
		return appSpec{}, fmt.Errorf("[config:parse] %s 中存在未知键: %s -> Hint: 可用键为 proto/app/type/port/target/depends/group",
			path, strings.Join(keys, ", "))
	}

	groups := make([]string, 0, len(f.Group))
	for _, g := range f.Group {
		if g.Name == "" {
			return appSpec{}, fmt.Errorf("[config:validate] %s: [[group]] 缺少 name -> Hint: 写 [[group]] 段并设 name", path)
		}
		groups = append(groups, g.Name)
	}

	return appSpec{
		Source:  path,
		Proto:   resolveProtoPath(path, f.Proto),
		App:     f.App,
		Type:    f.Type,
		Port:    f.Port,
		Target:  f.Target,
		Depends: f.Depends,
		Groups:  groups,
	}, nil
}

// resolveProtoPath 以 TOML 所在目录为基准解析 proto 路径，与执行 cwd 无关。
func resolveProtoPath(tomlPath, proto string) string {
	if proto == "" || filepath.IsAbs(proto) {
		return proto
	}
	return filepath.Join(filepath.Dir(tomlPath), proto)
}

// validateAppSpecs 执行全部契约校验；任何一项失败即返回错误。
//
// 校验顺序刻意从「单文件自身合法性」到「跨文件冲突」，便于用户逐层修正。
func validateAppSpecs(specs []appSpec) error {
	if len(specs) == 0 {
		return fmt.Errorf("[config:validate] 没有找到任何契约 -> Hint: 在 config/ 下放置 <proto>.<type>.prism.toml")
	}

	// ① 单份契约自检
	for _, s := range specs {
		if err := validateOneSpec(s); err != nil {
			return err
		}
	}

	// ② app 名唯一
	seenApp := map[string]string{}
	for _, s := range specs {
		if prev, dup := seenApp[s.App]; dup {
			return fmt.Errorf("[config:conflict] app 名重复: %q -> Hint: %s 与 %s 都声明了 app = %q，改成不同名字",
				s.App, prev, s.Source, s.App)
		}
		seenApp[s.App] = s.Source
	}

	// ③ (type, port) 唯一
	type key struct {
		t    string
		port int
	}
	seenPort := map[key]string{}
	for _, s := range specs {
		k := key{s.Type, s.Port}
		if prev, dup := seenPort[k]; dup {
			return fmt.Errorf("[config:conflict] (type=%s, port=%d) 冲突 -> Hint: %s 与 %s 使用了相同组合，换一个端口",
				s.Type, s.Port, prev, s.Source)
		}
		seenPort[k] = s.Source
	}

	// ④ proto 文件必须存在
	for _, s := range specs {
		if s.Proto == "" {
			return fmt.Errorf("[config:validate] %s: 缺少 proto 字段 -> Hint: proto = \"<相对本文件的 .proto 路径>\"", s.Source)
		}
		if _, err := os.Stat(s.Proto); err != nil {
			return fmt.Errorf("[config:validate] %s: proto 指向的文件不存在: %s -> Hint: 路径相对该 TOML 所在目录",
				s.Source, s.Proto)
		}
	}

	// ⑤ client 的 target 必须指向一个已声明的 server app
	appType := map[string]string{}
	for _, s := range specs {
		appType[s.App] = s.Type
	}
	for _, s := range specs {
		if s.Type != "client" {
			continue
		}
		if s.Target == "" {
			return fmt.Errorf("[config:validate] %s: client 必须声明 target -> Hint: target = \"<目标 server 的 app 名>\"", s.Source)
		}
		if t, ok := appType[s.Target]; !ok {
			return fmt.Errorf("[config:validate] %s: target %q 未在任何契约中声明 -> Hint: 先为它写一份 TOML",
				s.Source, s.Target)
		} else if t != "server" {
			return fmt.Errorf("[config:validate] %s: target %q 的类型是 %s，不是 server -> Hint: target 必须指向 type = \"server\" 的 app",
				s.Source, s.Target, t)
		}
	}

	// ⑥ depends 必须指向已存在的 app
	for _, s := range specs {
		for _, d := range s.Depends {
			if _, ok := appType[d]; !ok {
				return fmt.Errorf("[config:validate] %s: depends 中的 %q 未在任何契约中声明 -> Hint: 检查拼写，或为它写一份 TOML",
					s.Source, d)
			}
		}
	}

	// ⑦ depends 不得成环
	if _, err := orderApps(specs); err != nil {
		return err
	}
	return nil
}

// validateOneSpec 校验单份契约的字段合法性。
func validateOneSpec(s appSpec) error {
	if s.App == "" {
		return fmt.Errorf("[config:validate] %s: 缺少 app 字段 -> Hint: app = \"<输出目录名>\"", s.Source)
	}
	switch s.Type {
	case "server", "client":
	default:
		return fmt.Errorf("[config:validate] %s: type 必须是 server 或 client，得到 %q", s.Source, s.Type)
	}
	if s.Port <= 0 || s.Port > 65535 {
		return fmt.Errorf("[config:validate] %s: port 非法: %d -> Hint: 取值 1-65535", s.Source, s.Port)
	}
	if len(s.Groups) == 0 {
		return fmt.Errorf("[config:validate] %s: 至少需要一个 [[group]] -> Hint: 写 [[group]] 段并设 name", s.Source)
	}
	seen := map[string]bool{}
	for _, g := range s.Groups {
		if seen[g] {
			return fmt.Errorf("[config:validate] %s: group %q 重复声明", s.Source, g)
		}
		seen[g] = true
	}
	return nil
}

// orderApps 按 depends 做拓扑排序，返回启动顺序。
//
// 依赖先于被依赖者？不是——被依赖者必须先启动（A 依赖 B，则 B 先启动）。
// 发现环时返回错误并给出环上的 app 链。
func orderApps(specs []appSpec) ([]string, error) {
	deps := map[string][]string{}
	for _, s := range specs {
		deps[s.App] = s.Depends
	}

	const (
		unvisited = 0
		visiting  = 1
		done      = 2
	)
	state := map[string]int{}
	var order []string
	var stack []string

	var visit func(app string) error
	visit = func(app string) error {
		switch state[app] {
		case done:
			return nil
		case visiting:
			// 找到环：从栈中定位起点
			start := 0
			for i, v := range stack {
				if v == app {
					start = i
					break
				}
			}
			cycle := append(append([]string{}, stack[start:]...), app)
			return fmt.Errorf("[config:cycle] depends 存在循环依赖: %s -> Hint: 去掉其中一条 depends",
				strings.Join(cycle, " -> "))
		}
		state[app] = visiting
		stack = append(stack, app)
		for _, d := range deps[app] {
			if err := visit(d); err != nil {
				return err
			}
		}
		stack = stack[:len(stack)-1]
		state[app] = done
		order = append(order, app)
		return nil
	}

	names := make([]string, 0, len(deps))
	for name := range deps {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if err := visit(name); err != nil {
			return nil, err
		}
	}
	return order, nil
}

// cmdConfig 实现 `prism config` 子命令。
func cmdConfig(args []string) int {
	if len(args) == 0 {
		fmt.Print(configUsage)
		return 2
	}
	switch args[0] {
	case "check":
		return cmdConfigCheck(args[1:])
	case "-h", "--help", "help":
		fmt.Print(configUsage)
		return 0
	}
	fmt.Print(configUsage)
	return 2
}

// configUsage 是 prism config 的用法说明。
const configUsage = `用法:
  prism config check [-dir config]   校验 config/ 下的全部契约

校验项:
  · 每份契约的 app / type / port / [[group]] 合法性
  · app 名全局唯一
  · (type, port) 组合全局唯一
  · proto 指向的文件存在（路径相对该 TOML）
  · client 的 target 指向已声明的 server
  · depends 指向已声明的 app
  · depends 无循环依赖
`

// cmdConfigCheck 校验 config 目录下的契约。
func cmdConfigCheck(args []string) int {
	dir := "config"
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-dir", "--dir":
			if i+1 >= len(args) {
				fmt.Fprintln(os.Stderr, "-dir 需要一个目录参数")
				return 2
			}
			dir = args[i+1]
			i++
		case "-h", "--help", "help":
			fmt.Print(configUsage)
			return 0
		default:
			fmt.Print(configUsage)
			return 2
		}
	}

	specs, err := loadAppSpecs(dir)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}
	if len(specs) == 0 {
		fmt.Printf("! %s 下没有契约文件，跳过\n", dir)
		return 0
	}
	if err := validateAppSpecs(specs); err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}

	order, err := orderApps(specs)
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}
	fmt.Printf("✓ %d 份契约校验通过\n", len(specs))
	for _, s := range specs {
		fmt.Printf("  %-16s %-6s port=%-6d groups=%s\n", s.App, s.Type, s.Port, strings.Join(s.Groups, ","))
	}
	fmt.Printf("\n启动顺序（被依赖者优先）：%s\n", strings.Join(order, " → "))
	return 0
}
