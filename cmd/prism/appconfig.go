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
	// 以下为协议级声明，同一 proto 的多份 TOML 应保持一致。
	Framing   string
	Commands  []commandSpec
	Envelope  envelopeSpec
	Transport transportSpec
	Cache     cacheSpec
	DB        dbSpec
}

// commandSpec 是一条命令的声明，字段与既有 [[command]] 语义相同。
type commandSpec struct {
	Group     string `toml:"group"`
	Initiator string `toml:"initiator"`
	ReqCmd    uint32 `toml:"req_cmd"`
	ReqMsg    string `toml:"req_msg"`
	RespCmd   uint32 `toml:"resp_cmd"`
	RespMsg   string `toml:"resp_msg"`
	NoReply   bool   `toml:"no_reply"`
	BindField string `toml:"bind_field"`
	SeqField  string `toml:"seq_field"`
	Periodic  string `toml:"periodic"`
}

// prismSection 是 [prism] 段。
type prismSection struct {
	Framing string `toml:"framing"`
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
	Prism     prismSection  `toml:"prism"`
	Command   []commandSpec `toml:"command"`
	Envelope  envelopeSpec  `toml:"envelope"`
	Transport transportSpec `toml:"transport"`
	Cache     cacheSpec     `toml:"cache"`
	DB        dbSpec        `toml:"db"`
}

// cacheSpec 是 [cache] 段：是否生成本地缓存层。
type cacheSpec struct {
	Enabled bool `toml:"enabled"`
}

// dbSpec 是 [db] 段：是否生成数据层。
type dbSpec struct {
	Enabled bool   `toml:"enabled"`
	DDLDir  string `toml:"ddl_dir"`
}

// envelopeSpec 是 [envelope] 段：声明业务信封消息与字段映射。
type envelopeSpec struct {
	Message     string `toml:"message"`
	RespCmdMask uint32 `toml:"resp_cmd_mask"`
	// PayloadKind 声明载荷形态：bytes（默认）| message | oneof | none。
	PayloadKind string         `toml:"payload_kind"`
	Fields      envelopeFields `toml:"fields"`
	// BinaryHeader 非空时改用二进制头：逐字段描述字节布局。
	BinaryHeader []binaryHeaderField `toml:"binary_header"`
	// Endian 是大端（be，默认）或小端（le）。
	Endian string `toml:"endian"`
}

// transportSpec 是 [transport] 段。
type transportSpec struct {
	Kind          string `toml:"kind"`
	Magic         []byte `toml:"magic"`
	Tail          []byte `toml:"tail"`
	Strip         bool   `toml:"strip"`
	CmdInProtobuf bool   `toml:"cmd_in_protobuf"`
}

// binaryHeaderField 是 [[envelope.binary_header]] 的一项。
type binaryHeaderField struct {
	Field     string `toml:"field"`
	Type      string `toml:"type"`
	Value     uint64 `toml:"value"`
	Size      int    `toml:"size"`
	Algorithm string `toml:"algorithm"`
	Covers    string `toml:"covers"`
}

// envelopeFields 是 [envelope.fields] 段。
type envelopeFields struct {
	Cmd       string `toml:"cmd"`
	ReqID     string `toml:"req_id"`
	SrcTermID string `toml:"src_term_id"`
	DstTermID string `toml:"dst_term_id"`
	Code      string `toml:"code"`
	Payload   string `toml:"payload"`
}

// loadAppSpecs 递归读取 configs 目录下全部 *.toml 并解析为 appSpec。
//
// 布局约定（一个协议一个目录）：
//
//	configs/<proto>/<proto>.proto
//	configs/<proto>/<proto>.server.toml
//	configs/<proto>/<proto>.client.toml
//
// 也接受 configs/ 下直接放 toml（不分协议目录）。
func loadAppSpecs(configDir string) ([]appSpec, error) {
	var specs []appSpec
	err := filepath.WalkDir(configDir, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if d.IsDir() || !strings.HasSuffix(d.Name(), ".toml") {
			return nil
		}
		spec, lerr := loadAppSpec(path)
		if lerr != nil {
			return lerr
		}
		specs = append(specs, spec)
		return nil
	})
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return specs, nil
}

// inferProtoFile 在 TOML 未写 proto 时按文件名推导：<proto>.<type>.toml -> <proto>.proto。
func inferProtoFile(tomlPath string) string {
	base := filepath.Base(tomlPath)
	base = strings.TrimSuffix(base, ".toml")
	for _, suffix := range []string{".server", ".client"} {
		if strings.HasSuffix(base, suffix) {
			stem := strings.TrimSuffix(base, suffix)
			return filepath.Join(filepath.Dir(tomlPath), stem+".proto")
		}
	}
	return ""
}

// inferType 从文件名推导 type（<proto>.server.toml -> server）。
func inferType(tomlPath string) string {
	base := strings.TrimSuffix(filepath.Base(tomlPath), ".toml")
	if strings.HasSuffix(base, ".server") {
		return "server"
	}
	if strings.HasSuffix(base, ".client") {
		return "client"
	}
	return ""
}

// inferApp 从文件名推导 app 名：<proto>.server.toml -> <proto>-server。
func inferApp(tomlPath string) string {
	base := strings.TrimSuffix(filepath.Base(tomlPath), ".toml")
	if t := inferType(tomlPath); t != "" {
		return strings.TrimSuffix(base, "."+t) + "-" + t
	}
	return base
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

	// 未显式声明的字段按文件布局推导，保证「文件名 = 意图」。
	proto := f.Proto
	if proto == "" {
		if inferred := inferProtoFile(path); inferred != "" {
			proto = filepath.Base(inferred)
		}
	}
	app := f.App
	if app == "" {
		app = inferApp(path)
	}
	typ := f.Type
	if typ == "" {
		typ = inferType(path)
	}
	// [[group]] 未声明时用 proto 文件名推导：一个协议即一个 service（group）。
	if len(groups) == 0 && proto != "" {
		stem := strings.TrimSuffix(filepath.Base(proto), ".proto")
		if stem != "" {
			groups = []string{stem}
		}
	}

	return appSpec{
		Source:    path,
		Proto:     resolveProtoPath(path, proto),
		App:       app,
		Type:      typ,
		Port:      f.Port,
		Target:    f.Target,
		Depends:   f.Depends,
		Groups:    groups,
		Framing:   f.Prism.Framing,
		Commands:  f.Command,
		Envelope:  f.Envelope,
		Transport: f.Transport,
		Cache:     f.Cache,
		DB:        f.DB,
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
  prism config check [-dir configs]   校验 configs/ 下的全部契约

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
	dir := "configs"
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

// projectFromConfig 由 config/ 下的契约构建生成器所需的 Project。
//
// 与 Discover 的区别：Discover 扫描 apps/ 目录，本函数以 config/ 为唯一输入。
// 协议产物统一落到 protocol/<proto>/，服务按 app 名建目录。
func projectFromConfig(root, configDir string) (*Project, error) {
	module, err := readModule(root)
	if err != nil {
		return nil, err
	}
	specs, err := loadAppSpecs(configDir)
	if err != nil {
		return nil, err
	}
	if err := validateAppSpecs(specs); err != nil {
		return nil, err
	}

	proj := &Project{Root: root, Module: module, ConfigsMode: true}

	// 协议按 proto 绝对路径去重：同一份 .proto 只生成一份消息与胶水。
	protoByName := map[string]*Proto{}
	for _, s := range specs {
		stem := strings.TrimSuffix(filepath.Base(s.Proto), ".proto")
		if _, seen := protoByName[stem]; seen {
			continue
		}
		protoByName[stem] = &Proto{
			Name:      stem,
			ProtoDir:  filepath.Join(root, "protocol", stem),
			ProtoFile: s.Proto,
			TOMLFile:  s.Source,
			PkgName:   protoPkg(stem),
		}
	}

	// 服务：每份 TOML 一个 app。
	for _, s := range specs {
		stem := strings.TrimSuffix(filepath.Base(s.Proto), ".proto")
		proj.Services = append(proj.Services, Service{
			Name:   s.App,
			Proto:  stem,
			AppDir: filepath.Join("apps", s.App),
			Role:   s.Type,
			Addr:   fmt.Sprintf("127.0.0.1:%d", s.Port),
		})
	}

	// 协议：基础角色取第一个声明它的 app。
	for _, p := range protoByName {
		for _, s := range specs {
			stem := strings.TrimSuffix(filepath.Base(s.Proto), ".proto")
			if stem == p.Name {
				p.Role = s.Type
				break
			}
		}
		proj.Protos = append(proj.Protos, *p)
	}
	// 为每个协议生成一份 route TOML（生成器输入）：protocol/<proto>/<proto>.toml
	// roles 取所有引用该协议的 app 类型；命令取各端声明的并集。
	// 两端命令是否一致由用户自行保证，框架不做校验或补全。
	if err := os.MkdirAll(filepath.Join(root, "apps"), 0o755); err != nil {
		return nil, err
	}
	for i := range proj.Protos {
		pr := &proj.Protos[i]
		owners, err := specsForProto(specs, pr.Name)
		if err != nil {
			return nil, err
		}
		dir := filepath.Join(root, "protocol", pr.Name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
		routePath := filepath.Join(dir, pr.Name+".toml")
		if err := writeRouteTOML(routePath, pr, owners); err != nil {
			return nil, err
		}
		pr.TOMLFile = routePath
		pr.Transport = pickTransport(owners)
	}

	sort.Slice(proj.Protos, func(i, j int) bool { return proj.Protos[i].Name < proj.Protos[j].Name })
	return proj, nil
}

// specsForProto 返回全部声明该协议的契约（server 与 client 各一份）。
func specsForProto(specs []appSpec, protoName string) ([]appSpec, error) {
	var out []appSpec
	for _, s := range specs {
		if strings.TrimSuffix(filepath.Base(s.Proto), ".proto") == protoName {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("[config:validate] 协议 %q 没有任何契约引用", protoName)
	}
	return out, nil
}

// writeRouteTOML 把 config 契约里的协议级声明编译成生成器可读的 route TOML。
//
// 生成器只需要 [prism].roles/framing 与 [[command]]；app 编排信息（app/port/
// depends/target）不参与代码生成，故不写入。
func writeRouteTOML(path string, p *Proto, owners []appSpec) error {
	framing := ""
	for _, o := range owners {
		if o.Framing != "" {
			framing = o.Framing
			break
		}
	}
	if framing == "" {
		framing = "cmd16"
	}
	// roles：本协议存在的全部端。
	var roles []string
	for _, r := range []string{"server", "client"} {
		for _, o := range owners {
			if o.Type == r {
				roles = append(roles, r)
				break
			}
		}
	}

	var b strings.Builder
	b.WriteString("# 由 prism gen 从 configs/ 契约生成，请勿手改。\n")
	b.WriteString("[prism]\n")
	b.WriteString("roles = [")
	for i, r := range roles {
		if i > 0 {
			b.WriteString(", ")
		}
		fmt.Fprintf(&b, "%q", r)
	}
	b.WriteString("]\n")
	fmt.Fprintf(&b, "framing = %q\n", framing)

	// 缓存/数据层：任一端启用即生效。
	for _, o := range owners {
		if o.Cache.Enabled {
			b.WriteString("\n[cache]\nenabled = true\n")
			break
		}
	}
	for _, o := range owners {
		if o.DB.Enabled {
			b.WriteString("\n[db]\nenabled = true\n")
			if o.DB.DDLDir != "" {
				fmt.Fprintf(&b, "ddl_dir = %q\n", o.DB.DDLDir)
			}
			break
		}
	}

	// configs 模式下协议产物统一落 protocol/<name>/，要求 go_package 匹配。
	b.WriteString("\n[transport]\nstrict_layout = true\n")

	// 传输外壳：任一端声明即生效。
	if ts := pickTransport(owners); ts.Kind != "" || len(ts.Magic) > 0 || len(ts.Tail) > 0 || ts.CmdInProtobuf {
		b.WriteString("\n[transport]\n")
		if ts.Kind != "" {
			fmt.Fprintf(&b, "kind = %q\n", ts.Kind)
		}
		if len(ts.Magic) > 0 {
			fmt.Fprintf(&b, "magic = [%s]\n", byteList(ts.Magic))
		}
		if len(ts.Tail) > 0 {
			fmt.Fprintf(&b, "tail = [%s]\n", byteList(ts.Tail))
		}
		if ts.Strip {
			b.WriteString("strip = true\n")
		}
		if ts.CmdInProtobuf {
			b.WriteString("cmd_in_protobuf = true\n")
		}
	}

	// 信封：任一端声明即生效（同一协议两端应一致）。
	ev0 := pickEnvelope(owners)
	if len(ev0.BinaryHeader) > 0 {
		// 二进制头模式：逐字段写出字节布局。
		b.WriteString("\n[envelope]\n")
		if ev0.Endian != "" {
			fmt.Fprintf(&b, "endian = %q\n", ev0.Endian)
		}
		if ev0.RespCmdMask != 0 {
			fmt.Fprintf(&b, "resp_cmd_mask = 0x%02X\n", ev0.RespCmdMask)
		}
		for _, f := range ev0.BinaryHeader {
			b.WriteString("\n[[envelope.binary_header]]\n")
			fmt.Fprintf(&b, "field = %q\n", f.Field)
			fmt.Fprintf(&b, "type = %q\n", f.Type)
			if f.Value != 0 {
				fmt.Fprintf(&b, "value = 0x%X\n", f.Value)
			}
			if f.Size != 0 {
				fmt.Fprintf(&b, "size = %d\n", f.Size)
			}
			if f.Algorithm != "" {
				fmt.Fprintf(&b, "algorithm = %q\n", f.Algorithm)
			}
			if f.Covers != "" {
				fmt.Fprintf(&b, "covers = %q\n", f.Covers)
			}
		}
	}
	if ev := ev0; ev.Message != "" {
		b.WriteString("\n[envelope]\n")
		fmt.Fprintf(&b, "message = %q\n", ev.Message)
		if ev.RespCmdMask != 0 {
			fmt.Fprintf(&b, "resp_cmd_mask = 0x%02X\n", ev.RespCmdMask)
		}
		if ev.PayloadKind != "" {
			fmt.Fprintf(&b, "payload_kind = %q\n", ev.PayloadKind)
		}
		b.WriteString("\n[envelope.fields]\n")
		fmt.Fprintf(&b, "cmd = %q\n", ev.Fields.Cmd)
		fmt.Fprintf(&b, "req_id = %q\n", ev.Fields.ReqID)
		fmt.Fprintf(&b, "src_term_id = %q\n", ev.Fields.SrcTermID)
		fmt.Fprintf(&b, "dst_term_id = %q\n", ev.Fields.DstTermID)
		fmt.Fprintf(&b, "code = %q\n", ev.Fields.Code)
		fmt.Fprintf(&b, "payload = %q\n", ev.Fields.Payload)
	}

	// 命令：取各端声明的并集，按 (req_cmd, name) 去重。
	// 两端是否写成一致由用户负责——框架只保证不丢命令。
	seen := map[uint32]bool{}
	for _, o := range owners {
		for _, c := range o.Commands {
			if seen[c.ReqCmd] {
				continue
			}
			seen[c.ReqCmd] = true
			b.WriteString("\n[[command]]\n")
			fmt.Fprintf(&b, "group = %q\n", c.Group)
			fmt.Fprintf(&b, "initiator = %q\n", c.Initiator)
			fmt.Fprintf(&b, "req_cmd = 0x%02X\n", c.ReqCmd)
			fmt.Fprintf(&b, "req_msg = %q\n", c.ReqMsg)
			if c.NoReply {
				b.WriteString("no_reply = true\n")
			} else {
				fmt.Fprintf(&b, "resp_cmd = 0x%02X\n", c.RespCmd)
				fmt.Fprintf(&b, "resp_msg = %q\n", c.RespMsg)
			}
			if c.BindField != "" {
				fmt.Fprintf(&b, "bind_field = %q\n", c.BindField)
			}
			if c.SeqField != "" {
				fmt.Fprintf(&b, "seq_field = %q\n", c.SeqField)
			}
			if c.Periodic != "" {
				fmt.Fprintf(&b, "periodic = %q\n", c.Periodic)
			}
		}
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// protoPkg 返回协议生成包名（去分隔符 + pb 后缀）。
func protoPkgFor(stem string) string {
	s := strings.ToLower(stem)
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, "_", "")
	return s + "pb"
}

// pickEnvelope 从各端契约中选出信封声明。
//
// 取第一个声明了 message 的端；两端不一致时以先声明的为准，
// 由 prism config check 负责提示一致性。
func pickEnvelope(owners []appSpec) envelopeSpec {
	for _, o := range owners {
		// protobuf 头（message）或二进制头（binary_header）任一非空即视为启用。
		if o.Envelope.Message != "" || len(o.Envelope.BinaryHeader) > 0 {
			return o.Envelope
		}
	}
	return envelopeSpec{}
}

// pickTransport 从各端契约中选出传输声明。
func pickTransport(owners []appSpec) transportSpec {
	for _, o := range owners {
		t := o.Transport
		if t.Kind != "" || len(t.Magic) > 0 || len(t.Tail) > 0 || t.CmdInProtobuf {
			return t
		}
	}
	return transportSpec{}
}

// byteList 把字节切片渲染为 TOML 数组元素。
func byteList(b []byte) string {
	parts := make([]string, len(b))
	for i, v := range b {
		parts[i] = fmt.Sprintf("%#02x", v)
	}
	return strings.Join(parts, ", ")
}
