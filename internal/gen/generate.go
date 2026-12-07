package gen

import (
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// Options 控制一次生成的全部参数。
//
// 首选进程内入参：DescriptorSet + Route 都由 CLI 直接构建，不落任何中间文件。
// DescriptorPath / ConfigPath 仅保留给生成器自身的单元测试使用。
type GenOptions struct {
	// DescriptorSet 是已解析的 FileDescriptorSet；非空时优先于 DescriptorPath。
	DescriptorSet *descriptorpb.FileDescriptorSet
	// Route 是协议级声明；非空时优先于 ConfigPath，且不再读写任何 route TOML。
	Route *Route

	DescriptorPath string
	ConfigPath     string
	OnlyRole       string
	OutDir         string
	Module         string

	// APIOnly 只生成协议胶水，合并为单个 <APIFile>，供「目录即服务」架构使用。
	APIOnly bool
	// Layers 启用四层目录生成：controller/<group>、service/<group>、api.go、app_gen.go。
	// AppName 是目标 app 包名（apps/<AppName>/），ProtoImport 是协议产物包的 import 路径。
	Layers bool
	// APISubPkg 非空表示胶水落在消息包的子目录里（如 protocol/<proto>/server），
	// 此时本包需要 import 消息包并保留其类型前缀。
	APISubPkg   string
	AppName     string // 目录名（apps/<AppName>），用于拼 import 路径
	AppPackage  string // Go 包名，可能与目录名不同（如 ogcp_backup -> ogcpbackup）
	ProtoImport string
	// APIPackage 是合并后文件的 package 名，如 "ceisapi"。
	APIPackage string
	// APIFile 是合并后的文件名，默认 prism.pb.go。
	APIFile string
	// APIMsgImport / APIMsgAlias：派生角色胶水引用基础协议消息包。
	// 非空时保留消息包前缀并 import 该包（用于同一 proto 派生 client/server 两个服务）。
	APIMsgImport string
	APIMsgAlias  string

	Assets  bool
	Verbose bool
}

// RunGen 兼容旧签名：完整工程生成。
func RunGen(descriptorPath, configPath, onlyRole, outDir, moduleOverride string, assets, verbose bool) error {
	return RunGenWith(GenOptions{
		DescriptorPath: descriptorPath,
		ConfigPath:     configPath,
		OnlyRole:       onlyRole,
		OutDir:         outDir,
		Module:         moduleOverride,
		Assets:         assets,
		Verbose:        verbose,
	})
}

// RunGenWith 按 GenOptions 生成代码。
//
// configPath 为空时按惯例推导：<proto 目录>/<proto 名>.toml。
func RunGenWith(opts GenOptions) error {
	descriptorPath, configPath, onlyRole, outDir := opts.DescriptorPath, opts.ConfigPath, opts.OnlyRole, opts.OutDir
	moduleOverride, assets, verbose := opts.Module, opts.Assets, opts.Verbose
	fds := opts.DescriptorSet
	var err error
	if fds == nil {
		var data []byte
		data, err = os.ReadFile(descriptorPath)
		if err != nil {
			return fmt.Errorf("prism/gen: descriptor: %w", err)
		}
		fds, err = unmarshalDescriptorSet(data)
		if err != nil {
			return fmt.Errorf("prism/gen: descriptor: %w", err)
		}
	}

	var cfg *routeTable
	if opts.Route != nil {
		if err := checkRoute(opts.Route); err != nil {
			return err
		}
		cfg = opts.Route.toTable()
	} else {
		if configPath == "" {
			configPath, err = resolveConfig(fds)
			if err != nil {
				return err
			}
		}
		cfg, err = loadRouteTable(configPath)
		if err != nil {
			return err
		}
	}
	p, err := buildModel(fds, cfg)
	if err != nil {
		return err
	}
	if err := validate(p); err != nil {
		return err
	}

	// 按角色生成前必须走一遍完整校验：validate 会把信封字段的实际类型
	// （cmd 是否 enum、req_id 是否字符串）回写进 p.Envelope，
	// 四层生成（envelope_gen.go）依赖这些信息。跳过就会出现
	// `pkt.GetRequestId() != 0` 这类类型不匹配的代码。
	if err := validate(p); err != nil {
		return err
	}

	roles := p.Roles
	if onlyRole != "" {
		// 允许 "-role=client,server" 一次生成两端，合并为同一 package。
		want := strings.Split(onlyRole, ",")
		for i := range want {
			want[i] = strings.TrimSpace(want[i])
		}
		// 派生角色胶水（-api-msg-import）允许生成基础协议未声明的对侧角色，
		// 用于「同一 proto 同时产出 server 与 client」。
		if opts.APIMsgImport == "" {
			for _, r := range want {
				declared := false
				for _, pr := range p.Roles {
					if pr == r {
						declared = true
						break
					}
				}
				if !declared {
					return fmt.Errorf("prism/gen: role %q not declared in roles %v", r, p.Roles)
				}
			}
		}
		roles = want
	}

	if verbose || configPath != "" {
		fmt.Printf("[prism] proto=%s config=%s\n", p.Source, configPath)
	}
	protoDir := protoDirName(p.Source)
	module := moduleOverride
	if module == "" {
		module = projectModule(p)
	}
	if opts.Layers {
		return genLayers(p, roles, outDir, opts, verbose)
	}
	if opts.APIOnly {
		return genAPIOnly(p, roles, outDir, opts, verbose)
	}
	for _, role := range roles {
		if err := genRole(p, role, filepath.Join(outDir, "gen", protoDir, role), verbose); err != nil {
			return fmt.Errorf("%s/%s: %w", p.Source, role, err)
		}
		if err := genProject(p, role, outDir, module, protoDir, verbose); err != nil {
			return fmt.Errorf("%s/%s project: %w", p.Source, role, err)
		}
	}
	if assets {
		if err := writeAssets(outDir, p); err != nil {
			return fmt.Errorf("prism/gen: assets: %w", err)
		}
		if verbose {
			fmt.Println("[prism] assets: prism_test/schema.json, prism_test/*.default.flow.json")
		}
	}
	return nil
}

// genAPIOnly 只生成协议胶水并合并成单个文件，供目录即服务架构使用。
//
// roles 可以有多于一个：同一份协议同时定义 server 与 client 时，
// 两端的胶水合并进同一个文件、同一个 package，避免重复声明。
func genAPIOnly(p *Protocol, roles []string, outDir string, opts GenOptions, verbose bool) error {
	if len(roles) == 0 {
		return fmt.Errorf("[gen:api-only] 没有 role -> Hint: 检查 [prism].roles 或 configs 下的 type")
	}
	// 多 role 分别落到 outDir/server 与 outDir/client 两个子包，
	// 各自是独立 package，不会重复声明。
	if len(roles) > 1 {
		for _, role := range roles {
			sub := filepath.Join(outDir, role)
			if err := os.MkdirAll(sub, 0o755); err != nil {
				return err
			}
			subOpts := opts
			subOpts.APIPackage = opts.APIPackage + role
			subOpts.APISubPkg = role
			if err := genAPIOnly(p, []string{role}, sub, subOpts, verbose); err != nil {
				return err
			}
		}
		return nil
	}
	pkg := opts.APIPackage
	if pkg == "" {
		pkg = p.PkgName + "api"
	}
	name := opts.APIFile
	if name == "" {
		name = "prism.pb.go"
	}

	role := roles[0]
	files, _, err := renderRole(p, role)
	if err != nil {
		return err
	}
	// 子包模式（server/client 分子目录）时，本包不是消息包本身：
	// 必须 import 消息包并保留类型前缀。用 MsgImport/MsgAlias 表达这种关系。
	selfPath := p.PkgPath
	msgAlias := opts.APIMsgAlias
	msgImport := opts.APIMsgImport
	if opts.APISubPkg != "" {
		selfPath = "" // 不要剔除消息包 import
		msgAlias = p.PkgName
		// 消息包路径由 CLI 给出（<module>/internal/pb/<group>），
		// p.PkgPath 来自 descriptor 的 go_package，可能为空。
		if opts.APIMsgImport != "" {
			msgImport = opts.APIMsgImport
		} else {
			msgImport = p.PkgPath
		}
		if msgImport == "" {
			return fmt.Errorf("[gen:api-only] 双端协议缺少消息包 import -> Hint: 由 prism gen 传入 -api-msg-import")
		}
	}
	content := mergeRoleFiles(files, mergeOptions{
		Pkg: pkg, Role: role, SelfPath: selfPath, MsgPkg: p.PkgName,
		MsgAlias: msgAlias, MsgImport: msgImport,
		MsgTypes: messageTypes(p),
	})
	if _, err := WriteGenerated(filepath.Join(outDir, name), []byte(content)); err != nil {
		return err
	}
	if verbose {
		fmt.Printf("[prism] %s api -> %s/%s\n", strings.Join(roles, "+"), outDir, name)
	}
	return nil
}

// messageTypes 返回协议命令用到的消息类型（去重、有序）。
func messageTypes(p *Protocol) []string {
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, c := range p.Commands {
		add(c.Name)
		add(c.ResType)
	}
	return out
}

// protoDirName 取协议所在目录名作为输出子目录（proto/ceis/ceis.proto -> ceis）。
func protoDirName(source string) string {
	dir := filepath.Base(filepath.Dir(source))
	if dir == "." || dir == "/" {
		return strings.TrimSuffix(filepath.Base(source), ".proto")
	}
	return dir
}

func genRole(p *Protocol, role, dir string, verbose bool) error {
	files, skels, err := renderRole(p, role)
	if err != nil {
		return err
	}

	var written, unchanged, created, skipped int

	for _, name := range sortedKeys(files) {
		changed, err := WriteGenerated(filepath.Join(dir, name), []byte(files[name]))
		if err != nil {
			return err
		}
		if changed {
			written++
			if verbose {
				fmt.Printf("[prism]   + %s/%s\n", role, name)
			}
		} else {
			unchanged++
			if verbose {
				fmt.Printf("[prism]   = %s/%s\n", role, name)
			}
		}
	}
	for _, name := range sortedKeys(skels) {
		isNew, err := WriteSkeleton(filepath.Join(dir, name), []byte(skels[name]))
		if err != nil {
			return err
		}
		if isNew {
			created++
			if verbose {
				fmt.Printf("[prism]   * %s/%s (skeleton)\n", role, name)
			}
		} else {
			skipped++
			if verbose {
				fmt.Printf("[prism]   - %s/%s (skeleton kept)\n", role, name)
			}
		}
	}

	fmt.Printf("[prism] %-6s generated %d (changed %d) | skeletons %d (new %d)\n",
		role, len(files), written, len(skels), created)
	return nil
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// resolveConfig 按惯例推导路由表路径。
//
// 描述符里的文件名是相对 protoc include 根的，因此依次尝试：
//   - <proto 名>.toml            （protoc -I .）
//   - proto/<proto 名>.toml      （protoc -I proto）
//
// 都找不到时列出尝试过的路径，要求显式传 -config。
func resolveConfig(fds *descriptorpb.FileDescriptorSet) (string, error) {
	if len(fds.File) == 0 {
		return "", fmt.Errorf("prism/gen: empty descriptor set")
	}
	src := strings.TrimSuffix(fds.File[len(fds.File)-1].GetName(), ".proto")
	candidates := []string{src + ".toml", filepath.Join("proto", src+".toml")}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("prism/gen: config not found (tried %v); pass -config", candidates)
}

// renderRole 产出某角色的全部文件内容。
func renderRole(p *Protocol, role string) (files, skeletons map[string]string, err error) {
	files = map[string]string{
		"z_protocol.pb.go": renderProtocol(p, role),
		"z_handlers.pb.go": renderHandlers(p, role),
		"z_service.pb.go":  renderService(p, role),
	}
	if tasks := renderTasks(p, role); tasks != "" {
		files["z_tasks.pb.go"] = tasks
	}
	if sc := renderSelfCheck(p, role); sc != "" {
		files["z_selfcheck.pb.go"] = sc
	}
	// gen/ 只放协议胶水：业务骨架统一落在 handler/<group>/
	return files, nil, nil
}

func goType(p *Protocol, name string) string {
	if name == "" {
		return ""
	}
	return p.PkgName + "." + name
}

func header(pkg string) string {
	return Marker + "\n\npackage " + pkg + "\n\n"
}

// ---------------------------------------------------------------------------
// z_protocol.pb.go
// ---------------------------------------------------------------------------

func renderProtocol(p *Protocol, role string) string {
	var b strings.Builder
	b.WriteString(header(role))
	b.WriteString("import (\n")
	b.WriteString("\t\"time\"\n\n")
	b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	fmt.Fprintf(&b, "\t%q\n\n", p.PkgPath)
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	b.WriteString(")\n\n")

	b.WriteString("// NewMessage 按命令号构造空消息（编译期工厂，零反射）。\nfunc NewMessage(cmd uint32) proto.Message {\n\tswitch cmd {\n")
	for _, c := range p.Commands {
		fmt.Fprintf(&b, "\tcase Cmd%s:\n\t\treturn &%s{}\n", c.Name, goType(p, c.Name))
	}
	b.WriteString("\t}\n\treturn nil\n}\n\n")

	b.WriteString("// 命令号常量。\nconst (\n")
	for _, c := range p.Commands {
		fmt.Fprintf(&b, "\tCmd%s uint32 = 0x%02X\n", c.Name, c.Code)
	}
	b.WriteString(")\n\n")

	// 本端视角的「请求」= 所有非应答命令（既包含本端发起的，也包含本端收到的）
	reqCodes := map[uint32]struct{}{}
	// 本端会收到的请求（用于 Decode）
	inReq := map[uint32]struct{}{}
	for _, c := range p.Commands {
		if !c.IsReply {
			reqCodes[c.Code] = struct{}{}
		}
		if p.directionOf(c, role) == "in-request" {
			inReq[c.Code] = struct{}{}
		}
	}
	b.WriteString("// requests 是本端视角的请求命令号（含本端发起与收到）。\nvar requests = map[uint32]struct{}{\n")
	for _, c := range p.Commands {
		if _, ok := reqCodes[c.Code]; ok {
			fmt.Fprintf(&b, "\tCmd%s: {},\n", c.Name)
		}
	}
	b.WriteString("}\n\n")

	b.WriteString("func isRequest(cmd uint32) bool { _, ok := requests[cmd]; return ok }\n\n")
	b.WriteString("// Protocol 实现 session.Matcher 与 interaction.Codec。\ntype Protocol struct{}\n\n")
	b.WriteString("var (\n\trequestSet = map[uint32]struct{}{\n")
	for _, c := range p.Commands {
		if !c.IsReply {
			fmt.Fprintf(&b, "\t\t0x%02X: {},\n", c.Code)
		}
	}
	b.WriteString("\t}\n\tpairs = map[uint32]uint32{\n")
	for _, c := range p.Commands {
		if !c.IsReply {
			var resp uint32
			if c.HasReply {
				if r, ok := p.ReplyOf(c.Code); ok {
					resp = r
				}
			}
			fmt.Fprintf(&b, "\t\t0x%02X: 0x%02X,\n", c.Code, resp)
		}
	}
	b.WriteString("\t}\n)\n\n")

	b.WriteString("// Matcher 用显式配对表判定应答（无掩码）。\n")
	b.WriteString("func (Protocol) Matcher() session.Matcher { return session.NewTableMatcher(pairs) }\n\n")
	b.WriteString("func (Protocol) IsReply(cmd uint32) bool {\n\tif _, ok := requestSet[cmd]; ok {\n\t\treturn false\n\t}\n\tfor _, resp := range pairs {\n\t\tif resp == cmd {\n\t\t\treturn true\n\t\t}\n\t}\n\treturn false\n}\n\n")
	b.WriteString("func (Protocol) RequestOf(replyCmd uint32) (uint32, bool) {\n\tfor req, resp := range pairs {\n\t\tif resp != 0 && resp == replyCmd {\n\t\t\treturn req, true\n\t\t}\n\t}\n\treturn 0, false\n}\n\n")
	b.WriteString("func (Protocol) ReplyOf(reqCmd uint32) (uint32, bool) {\n\tresp, ok := pairs[reqCmd]\n\tif !ok || resp == 0 {\n\t\treturn 0, false\n\t}\n\treturn resp, true\n}\n\n")

	b.WriteString("// Decode 解码本端会收到的请求。\nfunc (Protocol) Decode(cmd uint32, payload []byte) (proto.Message, error) {\n\tvar m proto.Message\n\tswitch cmd {\n")
	for _, c := range p.Commands {
		fmt.Fprintf(&b, "\tcase Cmd%s:\n\t\tm = &%s{}\n", c.Name, goType(p, c.Name))
	}
	b.WriteString("\tdefault:\n\t\treturn nil, interaction.ErrUnknownCommand\n\t}\n")
	b.WriteString("\tif err := proto.Unmarshal(payload, m); err != nil {\n\t\treturn nil, err\n\t}\n\treturn m, nil\n}\n\n")

	b.WriteString("// Encode 编码应答。\nfunc (Protocol) Encode(_ uint32, msg proto.Message) ([]byte, error) { return proto.Marshal(msg) }\n\n")

	b.WriteString("// Seq 返回请求的流水号；无 seq 的命令返回 0。\nfunc (Protocol) Seq(cmd uint32, msg proto.Message) uint64 {\n\tswitch cmd {\n")
	for _, c := range p.Commands {
		if c.Seq == "" {
			continue
		}
		fmt.Fprintf(&b, "\tcase Cmd%s:\n\t\tif m, ok := msg.(*%s); ok {\n\t\t\treturn uint64(m.%s)\n\t\t}\n", c.Name, goType(p, c.Name), goExported(c.Seq))
	}
	b.WriteString("\t}\n\treturn 0\n}\n")

	// seq 提取器
	b.WriteString("// RegisterSeq 为声明了 seq 的命令注册 wire 级提取器（不反序列化）。\nfunc RegisterSeq(p *session.Peer) {\n")
	for _, c := range p.Commands {
		if c.SeqField > 0 {
			fmt.Fprintf(&b, "\tp.SetExtractor(Cmd%s, func(b []byte) (uint64, bool) { return session.ScanVarintField(b, %d) })\n", c.Name, c.SeqField)
		}
	}
	b.WriteString("}\n")

	if hasPeriodic(p) {
		b.WriteString("\n// Periodic 返回周期命令及其周期。\nfunc (Protocol) Periodic() map[uint32]time.Duration {\n\treturn map[uint32]time.Duration{\n")
		for _, c := range p.Commands {
			if c.Periodic > 0 && !c.IsReply {
				fmt.Fprintf(&b, "\t\t0x%02X: time.Duration(%d),\n", c.Code, c.Periodic.Nanoseconds())
			}
		}
		b.WriteString("\t}\n}\n")
	}

	b.WriteString("\n// Framing 返回协议声明的分帧方式。\nfunc (Protocol) Framing() string { return \"")
	b.WriteString(p.Framing)
	b.WriteString("\" }\n")

	b.WriteString("\n// Meta 返回命令号到协议性质的映射。\nfunc (Protocol) Meta() map[uint32]interaction.CommandMeta {\n\treturn map[uint32]interaction.CommandMeta{\n")
	for _, c := range p.Commands {
		fmt.Fprintf(&b, "\t\t0x%02X: {Group: %q, NoReply: %v, IsReply: %v, ReplyOf: 0x%02X, Periodic: time.Duration(%d)},\n",
			c.Code, c.Group, c.NoReply, c.IsReply, c.ReplyOf, c.Periodic.Nanoseconds())
	}
	b.WriteString("\t}\n}\n")

	b.WriteString("\n// Groups 返回命令号到分组的映射。\nfunc (Protocol) Groups() map[uint32]string {\n\treturn map[uint32]string{\n")
	for _, c := range p.Commands {
		if c.Group == "" {
			continue
		}
		fmt.Fprintf(&b, "\t\t0x%02X: %q,\n", c.Code, c.Group)
	}
	b.WriteString("\t}\n}\n")
	return b.String()
}

// ---------------------------------------------------------------------------
// z_handlers.pb.go
// ---------------------------------------------------------------------------

func renderHandlers(p *Protocol, role string) string {
	var b strings.Builder
	b.WriteString(header(role))

	var any bool
	for _, g := range p.groups(role) {
		if len(p.commandsFor(role, "in-request", g)) > 0 {
			any = true
			break
		}
	}
	// 本端没有入站命令时不引入任何依赖，否则生成的包无法编译。
	if !any {
		b.WriteString("// 本端没有入站命令。\n")
		return b.String()
	}
	b.WriteString("import (\n")
	fmt.Fprintf(&b, "\t%q\n\n", p.PkgPath)
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString(")\n\n")

	for _, g := range p.groups(role) {
		cmds := p.commandsFor(role, "in-request", g)
		if len(cmds) == 0 {
			continue
		}
		any = true
		fmt.Fprintf(&b, "// %sHandler 是 %s 组的入站处理接口。\ntype %sHandler interface {\n", goExported(g), g, goExported(g))
		for _, c := range cmds {
			if c.NoReply {
				fmt.Fprintf(&b, "\t%s(ctx *interaction.Context, req *%s) error\n", c.Name, goType(p, c.Name))
				continue
			}
			fmt.Fprintf(&b, "\t%s(ctx *interaction.Context, req *%s) (*%s, error)\n", c.Name, goType(p, c.Name), goType(p, c.ResType))
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

// ---------------------------------------------------------------------------
// z_service.pb.go
// ---------------------------------------------------------------------------

func renderService(p *Protocol, role string) string {
	var b strings.Builder
	b.WriteString(header(role))

	bindCmd := findBindCommand(p, role)

	b.WriteString("import (\n\t\"context\"\n\n")
	fmt.Fprintf(&b, "\t%q\n\n", p.PkgPath)
	if bindCmd != nil {
		b.WriteString("\t\"google.golang.org/protobuf/proto\"\n\n")
	}
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString(")\n\n")

	if bindCmd != nil {
		fmt.Fprintf(&b, "// LoginCmd 是声明了 bind 的登录命令。\nconst LoginCmd uint32 = Cmd%s\n\n", bindCmd.Name)
		fmt.Fprintf(&b, "// BindKey 从登录请求提取连接身份。\nfunc BindKey(m proto.Message) string {\n\tr, ok := m.(*%s)\n\tif !ok {\n\t\treturn \"\"\n\t}\n\treturn r.%s\n}\n\n",
			goType(p, bindCmd.Name), goExported(bindCmd.Bind))
	}

	outGroups := groupsWith(p, role, "out-initiate")
	inGroups := groupsWith(p, role, "in-request")

	// Service 接口
	b.WriteString("// Service 是生成的本地服务接口（L7 只依赖它）。\ntype Service interface {\n")
	for _, g := range outGroups {
		fmt.Fprintf(&b, "\t// %s 返回 %s 组的出站能力。\n\t%s() %sAPI\n", goExported(g), g, goExported(g), goExported(g))
	}
	for _, g := range inGroups {
		fmt.Fprintf(&b, "\t// Register%sHandler 挂载 %s 组的业务实现。\n\tRegister%sHandler(%sHandler)\n", goExported(g), g, goExported(g), goExported(g))
	}
	b.WriteString("\t// Handlers 返回已注册的入站处理表。\n\tHandlers() map[uint32]interaction.Handler\n")
	if role == "server" && len(outGroups) > 0 {
		b.WriteString("\t// To 返回面向指定设备的出站能力（按身份定位，离线时调用返回 ErrOffline）。\n\tTo(clientID string) Service\n")
	}
	b.WriteString("}\n\n")

	// 实现
	b.WriteString("type service struct {\n")
	if role == "server" {
		b.WriteString("\tresolver func(string) interaction.Conn\n\ttarget   string\n")
	}
	if role == "client" {
		b.WriteString("\tconn interaction.Conn\n")
	}
	b.WriteString("\teg *interaction.Egress\n\thandlers map[uint32]interaction.Handler\n}\n\n")

	if role == "client" {
		b.WriteString("// NewService 构造客户端服务。\nfunc NewService(conn interaction.Conn, eg *interaction.Egress) Service {\n\treturn &service{conn: conn, eg: eg, handlers: make(map[uint32]interaction.Handler)}\n}\n\n")
	} else {
		b.WriteString("// NewService 构造服务端服务。\n// resolve 把设备身份解析为连接视图，通常传 assembly.Runtime.PeerConn。\nfunc NewService(resolve func(string) interaction.Conn, eg *interaction.Egress) Service {\n\treturn &service{resolver: resolve, eg: eg, handlers: make(map[uint32]interaction.Handler)}\n}\n\n")
		b.WriteString("func (s *service) To(clientID string) Service {\n\treturn &service{resolver: s.resolver, target: clientID, eg: s.eg, handlers: s.handlers}\n}\n\n")
	}

	b.WriteString("func (s *service) Handlers() map[uint32]interaction.Handler { return s.handlers }\n\n")

	// 出站组接口 + 实现
	for _, g := range outGroups {
		gn := goExported(g)
		cmds := p.commandsFor(role, "out-initiate", g)

		fmt.Fprintf(&b, "// %sAPI 是 %s 组的出站接口。\ntype %sAPI interface {\n", gn, g, gn)
		for _, c := range cmds {
			if c.NoReply || c.ResType == "" {
				if role == "client" {
					fmt.Fprintf(&b, "\t%s(ctx context.Context, req *%s) error\n", c.Name, goType(p, c.Name))
				} else {
					fmt.Fprintf(&b, "\t%s(ctx context.Context, req *%s) error\n", c.Name, goType(p, c.Name))
				}
				continue
			}
			if role == "client" {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, req *%s) (*%s, error)\n", c.Name, goType(p, c.Name), goType(p, c.ResType))
			} else {
				fmt.Fprintf(&b, "\t%s(ctx context.Context, req *%s) (*%s, error)\n", c.Name, goType(p, c.Name), goType(p, c.ResType))
			}
		}
		b.WriteString("}\n\n")

		fmt.Fprintf(&b, "type %sAPI struct {\n", unexport(gn))
		if role == "client" {
			b.WriteString("\tconn interaction.Conn\n")
		} else {
			b.WriteString("\tresolver func(string) interaction.Conn\n\ttarget   string\n")
		}
		b.WriteString("\teg *interaction.Egress\n}\n\n")

		fmt.Fprintf(&b, "func (s *service) %s() %sAPI {\n", gn, gn)
		if role == "client" {
			fmt.Fprintf(&b, "\treturn &%sAPI{conn: s.conn, eg: s.eg}\n}\n\n", unexport(gn))
		} else {
			fmt.Fprintf(&b, "\treturn &%sAPI{resolver: s.resolver, target: s.target, eg: s.eg}\n}\n\n", unexport(gn))
		}

		for _, c := range cmds {
			if c.NoReply || c.ResType == "" {
				if role == "client" {
					fmt.Fprintf(&b, "func (a *%sAPI) %s(ctx context.Context, req *%s) error {\n\treturn a.eg.Send(ctx, a.conn, Cmd%s, req)\n}\n\n", unexport(gn), c.Name, goType(p, c.Name), c.Name)
				} else {
					fmt.Fprintf(&b, "func (a *%sAPI) %s(ctx context.Context, req *%s) error {\n\treturn a.eg.Send(ctx, a.resolver(a.target), Cmd%s, req)\n}\n\n", unexport(gn), c.Name, goType(p, c.Name), c.Name)
				}
				continue
			}
			if role == "client" {
				fmt.Fprintf(&b, "func (a *%sAPI) %s(ctx context.Context, req *%s) (*%s, error) {\n\tres := &%s{}\n\tif err := a.eg.Call(ctx, a.conn, Cmd%s, req, res); err != nil {\n\t\treturn nil, err\n\t}\n\treturn res, nil\n}\n\n",
					unexport(gn), c.Name, goType(p, c.Name), goType(p, c.ResType), goType(p, c.ResType), c.Name)
			} else {
				fmt.Fprintf(&b, "func (a *%sAPI) %s(ctx context.Context, req *%s) (*%s, error) {\n\tres := &%s{}\n\tif err := a.eg.Call(ctx, a.resolver(a.target), Cmd%s, req, res); err != nil {\n\t\treturn nil, err\n\t}\n\treturn res, nil\n}\n\n",
					unexport(gn), c.Name, goType(p, c.Name), goType(p, c.ResType), goType(p, c.ResType), c.Name)
			}
		}
	}

	// 入站注册
	for _, g := range inGroups {
		gn := goExported(g)
		cmds := p.commandsFor(role, "in-request", g)
		fmt.Fprintf(&b, "func (s *service) Register%sHandler(h %sHandler) {\n", gn, gn)
		for _, c := range cmds {
			fmt.Fprintf(&b, "\ts.handlers[Cmd%s] = func(c *interaction.Context) error {\n", c.Name)
			if c.NoReply {
				fmt.Fprintf(&b, "\t\t// 单向命令：只可能返回 error，永不回包\n\t\treturn h.%s(c, c.Req.(*%s))\n\t}\n", c.Name, goType(p, c.Name))
				continue
			}
			fmt.Fprintf(&b, "\t\tres, err := h.%s(c, c.Req.(*%s))\n\t\tif err != nil {\n\t\t\tc.Err = err\n\t\t\treturn err\n\t\t}\n\t\tc.Resp = res\n\t\treturn nil\n\t}\n", c.Name, goType(p, c.Name))
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

func groupsWith(p *Protocol, role, direction string) []string {
	var out []string
	for _, g := range p.groups(role) {
		if len(p.commandsFor(role, direction, g)) > 0 {
			out = append(out, g)
		}
	}
	return out
}

// goExported 把 snake_case 转为 PascalCase，用于生成导出名。
func goExported(s string) string {
	parts := strings.Split(s, "_")
	out := parts[:0]
	for _, p := range parts {
		if p == "" {
			continue
		}
		out = append(out, strings.ToUpper(p[:1])+p[1:])
	}
	return strings.Join(out, "")
}

func unexport(s string) string {
	if s == "" {
		return s
	}
	return strings.ToLower(s[:1]) + s[1:]
}

func findBindCommand(p *Protocol, role string) *Command {
	for i := range p.Commands {
		c := &p.Commands[i]
		if c.Bind != "" && p.directionOf(*c, role) == "in-request" {
			return c
		}
	}
	return nil
}

// ---------------------------------------------------------------------------
// 骨架
// ---------------------------------------------------------------------------

// ---------------------------------------------------------------------------
// 可运行工程：main / handler / config / go.mod / Makefile
// ---------------------------------------------------------------------------

func projectModule(p *Protocol) string {
	for _, sep := range []string{"/internal/", "/gen/", "/pb/"} {
		if i := strings.Index(p.PkgPath, sep); i > 0 {
			return p.PkgPath[:i]
		}
	}
	return path.Base(p.PkgPath)
}

func genProject(p *Protocol, role, outDir, module, protoDir string, verbose bool) error {
	files := map[string]string{
		filepath.Join("cmd", role, "main.go"): renderMain(p, role, module, protoDir),
		filepath.Join("p", "z_p.go"):          renderP(p, role, module, protoDir),
	}
	skels := map[string]string{
		"go.mod":                   renderGoMod(module),
		"Makefile":                 renderMakefile(role, module, protoDir),
		filepath.Join("p", "p.go"): renderPUser(),
	}
	if p.CacheEnabled {
		skels[filepath.Join("cache", "cache.go")] = renderCachePackage()
	}
	if p.DBEnabled {
		tables, err := loadTables(filepath.Join(outDir, p.DDLDir))
		if err != nil {
			return err
		}
		if len(tables) == 0 {
			return fmt.Errorf("prism/gen: [db] enabled but no CREATE TABLE found in %s/*.sql", p.DDLDir)
		}
		files[filepath.Join(p.DDLDir, "embed.go")] = renderDDLEmbed()
		files[filepath.Join("db", "z_models.go")] = renderModels(module, tables)
		skels[filepath.Join("db", "db.go")] = renderDBStore()
	}
	for _, g := range p.groups(role) {
		// 有入站处理或有周期任务的组都需要业务实现
		if len(p.commandsFor(role, "in-request", g)) == 0 && len(p.periodicFor(role, g)) == 0 {
			continue
		}
		skels[filepath.Join("handler", g, "handlers.go")] = renderGroupHandlerPackage(p, role, module, protoDir, g)
	}

	for _, name := range sortedKeys(files) {
		changed, err := WriteGenerated(filepath.Join(outDir, name), []byte(files[name]))
		if err != nil {
			return err
		}
		if verbose {
			mark := "="
			if changed {
				mark = "+"
			}
			fmt.Printf("[prism]   %s %s\n", mark, name)
		}
	}
	if p.CacheEnabled {
		skels[filepath.Join("cache", "cache.go")] = renderCachePackage()
	}
	if p.DBEnabled {
		tables, err := loadTables(filepath.Join(outDir, p.DDLDir))
		if err != nil {
			return err
		}
		if len(tables) == 0 {
			return fmt.Errorf("prism/gen: [db] enabled but no CREATE TABLE found in %s/*.sql", p.DDLDir)
		}
		files[filepath.Join(p.DDLDir, "embed.go")] = renderDDLEmbed()
		files[filepath.Join("db", "z_models.go")] = renderModels(module, tables)
		skels[filepath.Join("db", "db.go")] = renderDBStore()
	}
	for _, name := range sortedKeys(skels) {
		isNew, err := WriteSkeleton(filepath.Join(outDir, name), []byte(skels[name]))
		if err != nil {
			return err
		}
		if verbose {
			mark := "-"
			if isNew {
				mark = "*"
			}
			fmt.Printf("[prism]   %s %s (skeleton)\n", mark, name)
		}
	}
	fmt.Printf("[prism] %-6s project at %s (%s)\n", role, outDir, module)
	return nil
}

func renderMain(p *Protocol, role, module, protoDir string) string {
	var b strings.Builder
	b.WriteString(header("main"))
	b.WriteString("import (\n\t\"context\"\n\t\"flag\"\n")
	if hasSelfCheck(p, role) {
		b.WriteString("\t\"fmt\"\n")
	}
	b.WriteString("\t\"log/slog\"\n\t\"os\"\n\t\"os/signal\"\n\t\"syscall\"\n\t\"time\"\n\n")
	fmt.Fprintf(&b, "\t%s %q\n", role, module+"/gen/"+protoDir+"/"+role)
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/assembly\"\n")
	if p.CacheEnabled {
		b.WriteString("\tpkgcache \"github.com/lucas-sw/prism/pkg/cache\"\n")
		fmt.Fprintf(&b, "\tappcache %q\n", module+"/cache")
	}
	if p.DBEnabled {
		b.WriteString("\tpkgdb \"github.com/lucas-sw/prism/pkg/db\"\n")
		fmt.Fprintf(&b, "\tappdb %q\n", module+"/db")
		fmt.Fprintf(&b, "\tappddl %q\n", module+"/"+p.DDLDir)
	}

	if role == "server" && hasSelfCheck(p, role) {
		b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	}
	if role == "client" && bindCommand(p) != nil {
		b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	}
	for _, g := range p.groups(role) {
		if len(p.commandsFor(role, "in-request", g)) == 0 && len(p.periodicFor(role, g)) == 0 {
			continue
		}
		fmt.Fprintf(&b, "\thandler%s %q\n", goExported(g), module+"/handler/"+g)
	}
	if role == "client" {
		fmt.Fprintf(&b, "\t%q\n", p.PkgPath)
	}
	fmt.Fprintf(&b, "\tappp %q\n", module+"/p")
	b.WriteString(")\n\n")

	b.WriteString("func main() {\n")
	fmt.Fprintf(&b, "\tcfgPath := flag.String(\"config\", \"proto/%s\", \"runtime config path\")\n", p.ProtoTOMLPath())
	b.WriteString("\tselfcheck := flag.Bool(\"selfcheck\", false, \"send every declared command once and report\")\n")
	b.WriteString("\tnoObserve := flag.Bool(\"no-observe\", false, \"disable the observe endpoint declared by [ui]\")\n")
	if role == "client" && hasSelfCheck(p, role) {
		b.WriteString("\tsim := flag.Bool(\"sim\", false, \"run a business simulation over every declared command\")\n")
	}
	if role == "client" {
		b.WriteString("\tdevice := flag.String(\"device\", \"\", \"override service.client_id\")\n")
	}
	b.WriteString("\tflag.Parse()\n\n")
	b.WriteString("\tlogger := assembly.NewLogger(assembly.LogOptions{Level: slog.LevelInfo})\n\n")
	b.WriteString("\tcfg, err := assembly.Load(*cfgPath)\n\tif err != nil {\n\t\tlogger.Error(\"load config\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n\n")
	if role == "client" {
		b.WriteString("\tif *device != \"\" {\n\t\tcfg.Service.ClientID = *device\n\t}\n")
	}
	b.WriteString("\tif *noObserve {\n\t\tcfg.UI.Enabled = false\n\t}\n\n")
	b.WriteString("\tctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)\n")
	b.WriteString("\tdefer stop()\n\n")

	bind := bindCommand(p)
	// ① Build：只给协议与连接装配，业务稍后注入
	if role == "client" && bind != nil {
		fmt.Fprintf(&b, "\tvar svc %s.Service\n\trt, err := assembly.Build(cfg, assembly.Blueprint{\n", role)
	} else {
		b.WriteString("\trt, err := assembly.Build(cfg, assembly.Blueprint{\n")
	}
	fmt.Fprintf(&b, "\t\tProtocol:  %s.Protocol{},\n\t\tSetupPeer: %s.RegisterSeq,\n", role, role)
	if bind != nil && role == "server" {
		fmt.Fprintf(&b, "\t\tLoginCmd:  %s.LoginCmd,\n\t\tLoginKey:  %s.BindKey,\n", role, role)
	}
	if role == "client" && bind != nil {
		b.WriteString("\t\tOnReconnect: func(ctx context.Context, peer *session.Peer) error {\n")
		fmt.Fprintf(&b, "\t\t\tif _, err := svc.%s().%s(ctx, &%s.%s{%s: cfg.Service.ClientID}); err != nil {\n",
			goExported(bind.Group), bind.GoName, p.PkgName, bind.GoName, goExported(bind.Bind))
		b.WriteString("\t\t\t\tlogger.Error(\"relogin\", \"err\", err)\n\t\t\t\treturn err\n\t\t\t}\n")
		b.WriteString("\t\t\tlogger.Info(\"relogin ok\", \"client_id\", cfg.Service.ClientID)\n\t\t\treturn nil\n\t\t},\n")
	}
	b.WriteString("\t\tLogger:    logger,\n\t})\n")
	b.WriteString("\tif err != nil {\n\t\tlogger.Error(\"build\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n\n")

	// ② Service：客户端绑动态连接视图，服务端绑按身份解析
	if role == "client" {
		fmt.Fprintf(&b, "\tsvc = %s.NewService(rt.ClientConn(), rt.Egress())\n\n", role)
	} else {
		fmt.Fprintf(&b, "\tsvc := %s.NewService(rt.PeerConn, rt.Egress())\n\n", role)
	}

	// ③ 可选 cache 层：在构造 handler 之前初始化
	if p.CacheEnabled {
		b.WriteString("\tkv := pkgcache.New(\n")
		b.WriteString("\t\tpkgcache.WithShards(cfg.Cache.Shards),\n")
		b.WriteString("\t\tpkgcache.WithTTL(cfg.Cache.DefaultTTLDuration),\n")
		b.WriteString("\t\tpkgcache.WithMaxEntries(cfg.Cache.MaxEntries),\n")
		b.WriteString("\t)\n")
		b.WriteString("\tcacheStore := appcache.New(kv)\n\n")
	}

	// ④ 可选数据层：打开 SQLite、执行 DDL 迁移、构造 Store
	if p.DBEnabled {
		b.WriteString("\trawDB, err := pkgdb.Open(cfg.DB.DSN,\n")
		b.WriteString("\t\tpkgdb.WithLogger(logger),\n")
		b.WriteString("\t\tpkgdb.WithLogSQL(cfg.DB.LogSQL),\n")
		b.WriteString("\t\tpkgdb.WithSlowThreshold(cfg.DB.SlowThresholdDuration),\n")
		b.WriteString("\t\tpkgdb.WithMaxReadConns(cfg.DB.MaxReadConns),\n")
		b.WriteString("\t\tpkgdb.WithBusyTimeout(cfg.DB.BusyTimeoutDuration),\n")
		b.WriteString("\t)\n")
		b.WriteString("\tif err != nil {\n\t\tlogger.Error(\"open db\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n")
		b.WriteString("\tif err := rawDB.Migrate(ctx, appddl.FS); err != nil {\n\t\tlogger.Error(\"migrate\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n")
		b.WriteString("\tdbStore := appdb.New(rawDB)\n\tdefer func() { _ = dbStore.Close() }()\n\n")
	}

	// ⑤ 初始化域内全局层 p：必须在任何协程启动前完成
	b.WriteString("\tif err := appp.Init(appp.Options{\n\t\tLog: logger,\n\t\tSvc: svc,\n")
	if p.CacheEnabled {
		b.WriteString("\t\tCache: cacheStore,\n")
	}
	if p.DBEnabled {
		b.WriteString("\t\tDB: dbStore,\n")
	}
	b.WriteString("\t}); err != nil {\n\t\tlogger.Error(\"p init\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n")
	b.WriteString("\tdefer appp.Close()\n\n")

	// ⑥ handler 注册（构造函数零参数，域内直接用 p.Log / p.Svc）
	handlerGroups := p.groups(role)
	needHandler := func(g string) bool {
		return len(p.commandsFor(role, "in-request", g)) > 0 || len(p.periodicFor(role, g)) > 0
	}
	for _, g := range handlerGroups {
		if !needHandler(g) {
			continue
		}
		fmt.Fprintf(&b, "\thandler%sImpl := handler%s.New()\n", goExported(g), goExported(g))
		if role == "client" && len(p.periodicFor(role, g)) > 0 {
			// 周期任务需要身份构造报文；身份来自配置，运行时可能被 -device 覆盖。
			fmt.Fprintf(&b, "\thandler%sImpl.ClientID = cfg.Service.ClientID\n", goExported(g))
			// 骨架里的业务形态字段给一个可运行的默认值，业务可自行改动。
			fmt.Fprintf(&b, "\thandler%sImpl.Init()\n", goExported(g))
		}
	}
	for _, g := range handlerGroups {
		if len(p.commandsFor(role, "in-request", g)) == 0 {
			continue
		}
		// 先挂到 Service 上（生成的分组接口只暴露 Register*Handler），再交给 Runtime。
		fmt.Fprintf(&b, "\tsvc.Register%sHandler(handler%sImpl)\n", goExported(g), goExported(g))
	}
	if len(p.inboundCommands(role)) > 0 {
		b.WriteString("\tif err := rt.RegisterHandlers(svc.Handlers()); err != nil {\n\t\tlogger.Error(\"register handlers\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n\n")
	}

	// ⑦ 周期任务
	var tasks []string
	for _, g := range handlerGroups {
		if len(p.periodicFor(role, g)) == 0 {
			continue
		}
		tasks = append(tasks, fmt.Sprintf("rt.RegisterTasks(%s.Register%sTasks(svc, handler%sImpl)...)", role, goExported(g), goExported(g)))
	}
	if len(tasks) > 0 {
		for _, t := range tasks {
			fmt.Fprintf(&b, "\tif err := %s; err != nil {\n\t\tlogger.Error(\"register tasks\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n", t)
		}
		b.WriteString("\n")
	}

	// ⑤ Start
	b.WriteString("\tif err := rt.Start(ctx); err != nil {\n\t\tlogger.Error(\"start\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n")
	b.WriteString("\tdefer func() {\n\t\tshutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)\n\t\tdefer cancel()\n\t\t_ = rt.Shutdown(shutdown)\n\t}()\n\n")

	// ⑥ 登录（重连时由框架回调重新登录，不重建 svc）
	if role == "client" && bind != nil {
		fmt.Fprintf(&b, "\tif _, err := svc.%s().%s(ctx, &%s.%s{%s: cfg.Service.ClientID}); err != nil {\n",
			goExported(bind.Group), bind.GoName, p.PkgName, bind.GoName, goExported(bind.Bind))
		b.WriteString("\t\tlogger.Error(\"login\", \"err\", err)\n\t\tos.Exit(1)\n\t}\n")
		b.WriteString("\tlogger.Info(\"login ok\", \"client_id\", cfg.Service.ClientID)\n")
		b.WriteString("\trt.Scheduler().Resume() // 登录完成，开启周期任务\n\n")
	}

	if role == "client" && hasSelfCheck(p, role) {
		b.WriteString("\tif *selfcheck {\n\t\tif !report(\"SELFCHECK client\", " + role + ".SelfCheck(ctx, svc)) {\n\t\t\tos.Exit(1)\n\t\t}\n\t\treturn\n\t}\n")
		b.WriteString("\tif *sim {\n\t\tif !report(\"BUSINESS SIM\", " + role + ".SelfCheck(ctx, svc)) {\n\t\t\tos.Exit(1)\n\t\t}\n\t\treturn\n\t}\n\n")
	}
	if role == "server" && hasSelfCheck(p, role) {
		b.WriteString("\tif *selfcheck {\n")
		b.WriteString("\t\tvar peer *session.Peer\n")
		b.WriteString("\t\tfor deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {\n")
		b.WriteString("\t\t\tif ps := rt.Peers(); len(ps) > 0 { peer = ps[0]; break }\n\t\t}\n")
		b.WriteString("\t\tif peer == nil {\n\t\t\tlogger.Error(\"selfcheck: no peer connected\")\n\t\t\tos.Exit(1)\n\t\t}\n")
		b.WriteString("\t\tif !report(\"server\", " + role + ".SelfCheck(ctx, svc, peer.ClientID())) {\n\t\t\tos.Exit(1)\n\t\t}\n\t\treturn\n\t}\n\n")
	}
	b.WriteString("\t<-ctx.Done()\n}\n")

	if hasSelfCheck(p, role) {
		fmt.Fprintf(&b, "\nfunc report(title string, checks []%s.Check) bool {\n\tfail := false\n\tfmt.Printf(\"\\n%%s\\n\", title)\n\tfor _, c := range checks {\n\t\tstatus := \"ok\"\n\t\tif c.Err != nil {\n\t\t\tstatus = c.Err.Error()\n\t\t\tfail = true\n\t\t}\n\t\tfmt.Printf(\"  0x%%02X  %%-30s %%s\\n\", c.Cmd, c.Msg, status)\n\t}\n\treturn !fail\n}\n", role)
	}
	return b.String()
}

// inboundCommands 返回本端全部入站请求命令。
func (p *Protocol) inboundCommands(role string) []Command {
	var out []Command
	for _, g := range p.groups(role) {
		out = append(out, p.commandsFor(role, "in-request", g)...)
	}
	return out
}

// periodicFor 返回本端作为发起方的某一组周期命令。
func (p *Protocol) periodicFor(role, group string) []Command {
	var out []Command
	for _, c := range p.Commands {
		if c.Periodic <= 0 || c.IsReply || c.Group != group {
			continue
		}
		if p.directionOf(c, role) != "out-initiate" {
			continue
		}
		out = append(out, c)
	}
	return out
}

func bindCommand(p *Protocol) *Command {
	for i := range p.Commands {
		if p.Commands[i].Bind != "" && !p.Commands[i].IsReply {
			return &p.Commands[i]
		}
	}
	return nil
}

// renderGroupHandlerPackage 生成某个分组的业务骨架包。
func renderGroupHandlerPackage(p *Protocol, role, module, protoDir, group string) string {
	pkg := group
	periodic := p.periodicFor(role, group)
	inbound := p.commandsFor(role, "in-request", group)

	var b strings.Builder
	fmt.Fprintf(&b, "// Package %s 是 %s 组的业务实现。\n", pkg, group)
	fmt.Fprintf(&b, "package %s\n\n", pkg)

	imports := []string{}
	if len(periodic) > 0 {
		imports = append(imports, "\t\"context\"")
	}
	if len(periodic) > 0 {
		imports = append(imports, fmt.Sprintf("\t%s %q", role, module+"/gen/"+protoDir+"/"+role))
	}
	if len(inbound) > 0 || len(periodic) > 0 {
		imports = append(imports, fmt.Sprintf("\t%q", p.PkgPath))
	}
	if len(inbound) > 0 {
		imports = append(imports, "\t\"github.com/lucas-sw/prism/pkg/interaction\"")
	}
	if len(imports) > 0 {
		b.WriteString("import (\n")
		for i, im := range imports {
			if i == 0 || strings.HasPrefix(im, "\t\"context\"") {
				b.WriteString(im + "\n")
				continue
			}
			b.WriteString(im + "\n")
		}
		b.WriteString(")\n\n")
	}

	fmt.Fprintf(&b, "// Handlers 实现 %s 组接口。\n", goExported(group))
	fmt.Fprintf(&b, "// 域内全局对象通过 import %q 直接访问，无需在构造函数透传。\n", module+"/p")
	b.WriteString("type Handlers struct {\n")
	if role == "client" && len(periodic) > 0 {
		b.WriteString("\t// ClientID 由生成的 main 注入（来自 [service] client_id 或 -device）。\n\tClientID string\n")
	}
	b.WriteString("}\n\n")
	b.WriteString("// New 构造业务实现。\nfunc New() *Handlers { return &Handlers{} }\n")

	if len(periodic) > 0 {
		fmt.Fprintf(&b, "\n// 编译期断言：本组周期任务必须由本类型实现。\nvar _ %s.%sTasks = (*Handlers)(nil)\n", role, goExported(group))
		if role == "client" {
			b.WriteString("\n// Init 周期任务的业务形态初始化，由生成的 main 在注册后调用。\nfunc (h *Handlers) Init() {}\n")
		}
	}

	for _, c := range inbound {
		b.WriteString("\n")
		if c.NoReply {
			fmt.Fprintf(&b, "func (h *Handlers) %s(ctx *interaction.Context, req *%s.%s) error {\n\treturn nil\n}\n",
				c.GoName, p.PkgName, c.GoName)
		} else {
			fmt.Fprintf(&b, "func (h *Handlers) %s(ctx *interaction.Context, req *%s.%s) (*%s.%s, error) {\n\treturn &%s.%s{}, nil\n}\n",
				c.GoName, p.PkgName, c.GoName, p.PkgName, c.ResType, p.PkgName, c.ResType)
		}
	}

	for _, c := range periodic {
		b.WriteString("\n")
		fmt.Fprintf(&b, "// Build%s 构造本轮要发送的 %s；返回 nil 表示本轮跳过。\n", c.Name, c.Name)
		fmt.Fprintf(&b, "func (h *Handlers) Build%s(ctx context.Context) (*%s.%s, error) {\n\treturn &%s.%s{}, nil\n}\n",
			c.Name, p.PkgName, c.Name, p.PkgName, c.Name)
		if !c.NoReply && c.ResType != "" {
			fmt.Fprintf(&b, "\n// On%s 在收到应答或失败后回调。\n", c.ResType)
			fmt.Fprintf(&b, "func (h *Handlers) On%s(ctx context.Context, ans *%s.%s, err error) {\n}\n", c.ResType, p.PkgName, c.ResType)
		}
	}
	return b.String()
}

func renderGoMod(module string) string {
	return "module " + module + "\n\ngo 1.21\n\nrequire (\n\tgithub.com/lucas-sw/prism v0.0.0\n\tgoogle.golang.org/protobuf v1.31.0\n)\n\nreplace github.com/lucas-sw/prism => ../\n"
}

func renderMakefile(role, module, protoDir string) string {
	return `MODULE  := ` + module + `
PROTO   := ` + protoDir + `
CMD     := ` + role + `
GOCACHE ?= /tmp/gocache-prism
BIN     := .bin

.PHONY: gen build bin run clean

# 生成协议胶水与工程装配（proto/<name>.proto + proto/<name>.toml）
gen: $(BIN)/protoc-gen-prism
	protoc -I proto \
		--descriptor_set_out=$(BIN)/$(PROTO).desc --include_imports \
		proto/$(PROTO).proto
	$(BIN)/protoc-gen-prism -descriptor=$(BIN)/$(PROTO).desc \
		-config=proto/$(PROTO).toml -role=` + role + ` -out=. -module=$(MODULE)

$(BIN)/protoc-gen-prism:
	@mkdir -p $(BIN)
	@if [ -f ../../Makefile ]; then \
		(cd ../.. && GOCACHE=$(GOCACHE) go build -o $(CURDIR)/$(BIN)/protoc-gen-prism ./cmd/protoc-gen-prism); \
	else \
		GOCACHE=$(GOCACHE) go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest && \
		cp "$$(go env GOPATH)/bin/protoc-gen-prism" $(BIN)/; \
	fi

# 类型检查
build: gen
	GOCACHE=$(GOCACHE) go build ./...

# 编译可执行文件
bin: gen
	@mkdir -p $(BIN)
	GOCACHE=$(GOCACHE) go build -o $(BIN)/$(notdir $(MODULE)) ./cmd/$(CMD)

run: bin
	./$(BIN)/$(notdir $(MODULE)) -config=proto/$(PROTO).toml

clean:
	rm -rf $(BIN) gen pb
`
}

// renderCachePackage 生成 cache 层骨架：业务可在此目录自由扩展强类型方法。
// 文件已存在时按骨架策略跳过，绝不覆盖用户代码。
func renderCachePackage() string {
	return `package cache

import (
	pkgcache "github.com/lucas-sw/prism/pkg/cache"
)

// Store 是业务缓存层，底层由框架注入高性能 KV。
// 用户可在此目录下自由扩展文件与强类型方法。
type Store struct {
	KV *pkgcache.Store
}

func New(kv *pkgcache.Store) *Store {
	return &Store{KV: kv}
}
`
}

// renderP 生成 p/z_p.go：服务域全局资源层（由生成器维护，每次覆盖）。
//
// 域内任意业务代码只需 import "<module>/p" 即可访问 Log/Svc（及按开关启用的 Cache/DB），
// 无需层层透传。Init 必须在 rt.Start 之前由 main 唯一调用一次。
func renderP(p *Protocol, role, module, protoDir string) string {
	var b strings.Builder
	b.WriteString(header("p"))
	b.WriteString("import (\n\t\"errors\"\n\t\"log/slog\"\n\t\"sync\"\n\n")
	fmt.Fprintf(&b, "\t%s %q\n", role, module+"/gen/"+protoDir+"/"+role)
	if p.CacheEnabled {
		fmt.Fprintf(&b, "\tappcache %q\n", module+"/cache")
	}
	if p.DBEnabled {
		fmt.Fprintf(&b, "\tappdb %q\n", module+"/db")
	}
	b.WriteString(")\n\n")

	b.WriteString("// 托管对象：Init 之后只读共享，域内可直接引用。\nvar (\n")
	b.WriteString("\tLog *slog.Logger\n")
	fmt.Fprintf(&b, "\tSvc %s.Service\n", role)
	if p.CacheEnabled {
		b.WriteString("\tCache *appcache.Store\n")
	}
	if p.DBEnabled {
		b.WriteString("\tDB *appdb.Store\n")
	}
	b.WriteString(")\n\n")

	b.WriteString("var (\n\tinitOnce sync.Once\n\tinitErr  error\n)\n\n")

	b.WriteString("// Options 是 Init 的装配入参，仅由 cmd/<role>/main.go 构造。\ntype Options struct {\n")
	b.WriteString("\tLog *slog.Logger\n")
	fmt.Fprintf(&b, "\tSvc %s.Service\n", role)
	if p.CacheEnabled {
		b.WriteString("\tCache *appcache.Store\n")
	}
	if p.DBEnabled {
		b.WriteString("\tDB *appdb.Store\n")
	}
	b.WriteString("}\n\n")

	b.WriteString("// Init 在服务启动任何协程之前完成域内全局对象的唯一一次初始化。\n")
	b.WriteString("// 重复调用返回错误，避免运行期被意外改写。\n")
	b.WriteString("func Init(opts Options) error {\n")
	b.WriteString("\tcalled := false\n")
	b.WriteString("\tinitOnce.Do(func() {\n")
	b.WriteString("\t\tcalled = true\n")
	b.WriteString("\t\tif opts.Log == nil {\n\t\t\tinitErr = errors.New(\"p: Log is required\")\n\t\t\treturn\n\t\t}\n")
	b.WriteString("\t\tif opts.Svc == nil {\n\t\t\tinitErr = errors.New(\"p: Svc is required\")\n\t\t\treturn\n\t\t}\n")
	b.WriteString("\t\tLog = opts.Log\n\t\tSvc = opts.Svc\n")
	if p.CacheEnabled {
		b.WriteString("\t\tCache = opts.Cache\n")
	}
	if p.DBEnabled {
		b.WriteString("\t\tDB = opts.DB\n")
	}
	b.WriteString("\t\tinitErr = initUser()\n")
	b.WriteString("\t})\n")
	b.WriteString("\tif !called {\n\t\treturn errors.New(\"p: already initialized\")\n\t}\n")
	b.WriteString("\treturn initErr\n}\n\n")

	b.WriteString("// Close 在服务优雅退出时调用，先释放用户自定义资源，再交由 main 关闭托管存储。\n")
	b.WriteString("func Close() error {\n\treturn closeUser()\n}\n")
	return b.String()
}

// renderPUser 生成 p/p.go 骨架：用户在此挂域内自定义全局对象，已存在不覆盖。
func renderPUser() string {
	return `package p

// 在此声明当前服务域内的自定义全局对象（第三方客户端、业务配置等）。
// 它们在本文件的两个钩子里初始化与释放，由生成的 Init/Close 自动调用。

func initUser() error {
	return nil
}

func closeUser() error {
	return nil
}
`
}

// renderTasks 为声明了 periodic 的本端命令生成按 group 组织的任务接口与注册器。
//
// 业务在 handler/<group> 里实现 Build<Req>（必选）与 On<Resp>（有应答时），
// 由生成物把「周期 + 构造 + 发送 + 回执」串起来。
func renderTasks(p *Protocol, role string) string {
	byGroup := p.periodicByGroup(role)
	if len(byGroup) == 0 {
		return ""
	}

	var b strings.Builder
	b.WriteString(header(role))
	b.WriteString("import (\n\t\"context\"\n\t\"time\"\n\n")
	fmt.Fprintf(&b, "\t%q\n\n", p.PkgPath)
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString(")\n\n")

	for _, entry := range byGroup {
		g, cmds := entry.group, entry.cmds
		gn := goExported(g)

		fmt.Fprintf(&b, "// %sTasks 是 %s 组的周期任务实现，由业务在 handler/%s 中提供。\n", gn, g, g)
		fmt.Fprintf(&b, "type %sTasks interface {\n", gn)
		for _, c := range cmds {
			fmt.Fprintf(&b, "\t// Build%s 构造本轮要发送的 %s；返回 nil 表示本轮跳过。\n", c.Name, c.Name)
			fmt.Fprintf(&b, "\tBuild%s(ctx context.Context) (*%s, error)\n", c.Name, goType(p, c.Name))
			if !c.NoReply && c.ResType != "" {
				fmt.Fprintf(&b, "\t// On%s 在收到应答或失败后回调。\n", c.ResType)
				fmt.Fprintf(&b, "\tOn%s(ctx context.Context, ans *%s, err error)\n", c.ResType, goType(p, c.ResType))
			}
		}
		b.WriteString("}\n\n")

		fmt.Fprintf(&b, "// Register%sTasks 把 %s 组的业务实现包装成调度任务。\n", gn, g)
		fmt.Fprintf(&b, "func Register%sTasks(svc Service, impl %sTasks) []interaction.Task {\n", gn, gn)
		b.WriteString("\treturn []interaction.Task{\n")
		for _, c := range cmds {
			fmt.Fprintf(&b, "\t\tnew%sTask(svc, impl),\n", c.Name)
		}
		b.WriteString("\t}\n}\n\n")

		for _, c := range cmds {
			fmt.Fprintf(&b, "type %sTask struct {\n\tsvc  Service\n\timpl %sTasks\n}\n\n", c.Name, gn)
			fmt.Fprintf(&b, "func new%sTask(svc Service, impl %sTasks) *%sTask {\n\treturn &%sTask{svc: svc, impl: impl}\n}\n\n",
				c.Name, gn, c.Name, c.Name)
			fmt.Fprintf(&b, "func (t *%sTask) Name() string { return %q }\n\n", c.Name, c.Name)
			fmt.Fprintf(&b, "func (t *%sTask) Interval() time.Duration { return time.Duration(%d) }\n\n", c.Name, c.Periodic.Nanoseconds())
			fmt.Fprintf(&b, "func (t *%sTask) Run(c *interaction.Context) error {\n", c.Name)
			fmt.Fprintf(&b, "\treq, err := t.impl.Build%s(c.Ctx())\n", c.Name)
			b.WriteString("\tif err != nil {\n\t\treturn err\n\t}\n")
			b.WriteString("\tif req == nil {\n\t\treturn nil // 本轮跳过\n\t}\n")
			if c.NoReply || c.ResType == "" {
				fmt.Fprintf(&b, "\treturn t.svc.%s().%s(c.Ctx(), req)\n}\n\n", gn, c.Name)
				continue
			}
			fmt.Fprintf(&b, "\tans, err := t.svc.%s().%s(c.Ctx(), req)\n", gn, c.Name)
			fmt.Fprintf(&b, "\tt.impl.On%s(c.Ctx(), ans, err)\n", c.ResType)
			b.WriteString("\treturn err\n}\n\n")
		}
	}
	return b.String()
}

// periodicGroups 是按 group 分组的周期命令。
type periodicGroup struct {
	group string
	cmds  []Command
}

// periodicByGroup 返回本端作为发起方的周期命令，按 group 分组。
func (p *Protocol) periodicByGroup(role string) []periodicGroup {
	var out []periodicGroup
	for _, g := range p.groups(role) {
		var cmds []Command
		for _, c := range p.Commands {
			if c.Periodic <= 0 || c.IsReply {
				continue
			}
			if c.Group != g || p.directionOf(c, role) != "out-initiate" {
				continue
			}
			cmds = append(cmds, c)
		}
		if len(cmds) > 0 {
			out = append(out, periodicGroup{group: g, cmds: cmds})
		}
	}
	return out
}

func hasPeriodic(p *Protocol) bool {
	for _, c := range p.Commands {
		if c.Periodic > 0 && !c.IsReply {
			return true
		}
	}
	return false
}

func hasSelfCheck(p *Protocol, role string) bool {
	return len(p.commandsFor(role, "out-initiate", "")) > 0 || len(outCommands(p, role)) > 0
}

func outCommands(p *Protocol, role string) []Command {
	var out []Command
	login := bindCommand(p)
	for _, c := range p.Commands {
		if c.IsReply || p.directionOf(c, role) != "out-initiate" {
			continue
		}
		if login != nil && c.Code == login.Code {
			continue
		}
		out = append(out, c)
	}
	return out
}

// renderSelfCheck 生成逐命令自检：发一条空请求，验证编码/分发/应答链路。
func renderSelfCheck(p *Protocol, role string) string {
	cmds := outCommands(p, role)
	if len(cmds) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString(header(role))
	b.WriteString("import (\n\t\"context\"\n\n")
	fmt.Fprintf(&b, "\t%q\n", p.PkgPath)
	b.WriteString(")\n\n")
	b.WriteString("// Check 是一条命令的自检结果。\ntype Check struct {\n\tCmd uint32\n\tMsg string\n\tErr error\n}\n\n")

	if role == "server" {
		b.WriteString("// SelfCheck 逐条发送本端可发起的命令（对端以 clientID 定位）。\nfunc SelfCheck(ctx context.Context, svc Service, clientID string) []Check {\n\tvar out []Check\n\ttarget := svc.To(clientID)\n")
	} else {
		b.WriteString("// SelfCheck 逐条发送本端可发起的命令。\nfunc SelfCheck(ctx context.Context, svc Service) []Check {\n\tvar out []Check\n")
	}
	for _, c := range cmds {
		call := fmt.Sprintf("svc.%s().%s(ctx, &%s.%s{})", goExported(c.Group), c.GoName, p.PkgName, c.GoName)
		if role == "server" {
			call = fmt.Sprintf("target.%s().%s(ctx, &%s.%s{})", goExported(c.Group), c.GoName, p.PkgName, c.GoName)
		}
		if c.NoReply {
			fmt.Fprintf(&b, "\tout = append(out, Check{0x%02X, %q, %s})\n", c.Code, c.GoName, call)
		} else {
			fmt.Fprintf(&b, "\t{\n\t\t_, err := %s\n\t\tout = append(out, Check{0x%02X, %q, err})\n\t}\n", call, c.Code, c.GoName)
		}
	}
	b.WriteString("\treturn out\n}\n")
	return b.String()
}
