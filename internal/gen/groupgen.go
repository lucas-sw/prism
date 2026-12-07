package gen

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// 本文件负责「按 group 生成四层结构」：
//
//	apps/<app>/controller/<group>/controller.go   生成器所有：消息转发与编排
//	apps/<app>/service/<group>/service.go         用户所有：业务实现（仅首次）
//	apps/<app>/api.go                             生成器所有：对外接口 + impler
//	apps/<app>/app_gen.go                         生成器所有：机械装配
//
// 与旧布局的区别：group 不再只是接口名，而要落到实际目录。

// groupArtifacts 是一份协议在某角色下按 group 切分后的产物。
type groupArtifacts struct {
	// Generated 每次覆盖：controller/<group>/controller.go、api.go、app_gen.go
	Generated map[string]string
	// Skeletons 仅首次：service/<group>/service.go
	Skeletons map[string]string
}

// buildGroupArtifacts 渲染某角色的四层产物。
func buildGroupArtifacts(p *Protocol, role, appPkg, appImport, protoImport, msgImport, msgPkg string) *groupArtifacts {
	a := &groupArtifacts{
		Generated: map[string]string{},
		Skeletons: map[string]string{},
	}

	groups := p.groups(role)
	for _, g := range groups {
		in := p.commandsFor(role, "in-request", g)
		out := p.commandsFor(role, "out-initiate", g)
		if len(in) == 0 && len(out) == 0 && len(p.periodicFor(role, g)) == 0 {
			continue
		}
		// controller 只服务「入站」：出站命令由业务层直接调用 Out 句柄，
		// 没有需要转发的入站请求时不需要控制器。
		if len(in) > 0 {
			a.Generated[filepath.Join("controller", g, "controller.go")] =
				renderGroupController(p, role, g, in, out, appImport, protoImport)
		}
		a.Skeletons[filepath.Join("service", g, "service.go")] =
			renderGroupService(p, g, in, out, protoImport)
	}

	var withCtl []string
	for _, g := range groups {
		if len(p.commandsFor(role, "in-request", g)) > 0 {
			withCtl = append(withCtl, g)
		}
	}
	a.Generated["api.go"] = renderAPIInterface(p, role, appPkg, appImport, groups)
	a.Generated["app_gen.go"] = renderAppGen(p, role, appPkg, appImport, groups, withCtl, protoImport)
	return a
}

// renderGroupController 生成 controller/<group>/controller.go：
// 只做协议入口、参数适配与校验，业务全部委托给 service/<group>。
// localType 去掉 goType 的包名前缀，改由本文件的 pb 别名统一限定。
func localType(p *Protocol, name string) string {
	if name == "" {
		return ""
	}
	// goType 会加上 "pb." 前缀（p.PkgName 即消息包别名），
	// 这里去掉它，再由调用方统一用前面的 pb 别名限定。
	return strings.TrimPrefix(name, p.PkgName+".")
}

func renderGroupController(p *Protocol, role, group string, in, out []Command, appImport, protoImport string) string {
	pkg := strings.ToLower(group)
	var b strings.Builder

	b.WriteString(generatedHeader())
	fmt.Fprintf(&b, "// Package %s 是 %s 端的 %s 分组控制器：负责协议入口与参数适配，\n", pkg, role, group)
	b.WriteString("// 业务逻辑实现于 service/" + pkg + "。\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)

	b.WriteString("import (\n\t\"fmt\"\n\n")
	fmt.Fprintf(&b, "\tpb %q\n", protoImport)
	fmt.Fprintf(&b, "\tsvc %q\n", appImport+"/service/"+pkg)
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString(")\n\n")

	fmt.Fprintf(&b, "// Controller 承载 %s 分组的入站转发。\n", group)
	b.WriteString("type Controller struct {\n\tsvc *svc.Service\n}\n\n")

	b.WriteString("// New 构造控制器。\n")
	b.WriteString("func New(s *svc.Service) *Controller { return &Controller{svc: s} }\n\n")

	b.WriteString("// Handlers 返回本分组的入站处理表，供装配层注册。\n")
	b.WriteString("func (c *Controller) Handlers() map[uint32]interaction.Handler {\n")
	b.WriteString("\treturn map[uint32]interaction.Handler{\n")
	for _, cmd := range in {
		fmt.Fprintf(&b, "\t\tpb.Cmd%s: c.%s,\n", cmd.Name, cmd.Name)
	}
	b.WriteString("\t}\n}\n\n")

	for _, cmd := range in {
		typ := localType(p, cmd.Name)
		fmt.Fprintf(&b, "// %s 处理 %s（0x%02X）：协议入口，业务委托给 service。\n", cmd.Name, cmd.Name, cmd.Code)
		fmt.Fprintf(&b, "func (c *Controller) %s(ctx *interaction.Context) error {\n", cmd.Name)
		fmt.Fprintf(&b, "\treq, ok := ctx.Req.(*pb.%s)\n", typ)
		b.WriteString("\tif !ok {\n\t\treturn fmt.Errorf(\"unexpected request type for " + cmd.Name + "\")\n\t}\n")
		// 请求对象整体透传：service 拿到强类型消息，
		// 既不会因字段增删破坏签名，也不会遇到空消息"未使用 req"的问题。
		if cmd.HasReply {
			fmt.Fprintf(&b, "\tres, err := c.svc.%s(ctx.Ctx(), req)\n", cmd.Name)
			b.WriteString("\tif err != nil {\n\t\tctx.Err = err\n\t\treturn err\n\t}\n")
			b.WriteString("\tctx.Resp = res\n\treturn nil\n")
		} else {
			fmt.Fprintf(&b, "\tif err := c.svc.%s(ctx.Ctx(), req); err != nil {\n", cmd.Name)
			b.WriteString("\t\tctx.Err = err\n\t\treturn err\n\t}\n\treturn nil\n")
		}
		b.WriteString("}\n\n")
	}
	return b.String()
}

// reqParam 生成 service 方法唯一的请求参数：强类型消息对象。
func reqParam(cmd Command) string {
	return "req *pb." + cmd.Name
}

// renderGroupService 生成 service/<group>/service.go：
// 用户所有，首次生成空实现，返回明确的「未实现」错误。
func renderGroupService(p *Protocol, group string, in, out []Command, protoImport string) string {
	pkg := strings.ToLower(group)
	var b strings.Builder

	fmt.Fprintf(&b, "// Package %s 是 %s 分组的业务实现（用户所有）。\n", pkg, group)
	b.WriteString("// 生成器只在首次创建本文件，之后不会覆盖；请在此实现业务逻辑。\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)

	// 没有入站命令（纯出站 group）时不需要任何 import 与错误变量。
	if len(in) > 0 {
		b.WriteString("import (\n\t\"context\"\n\t\"errors\"\n\t\"fmt\"\n\n")
		fmt.Fprintf(&b, "\tpb %q\n", protoImport)
		b.WriteString(")\n\n")
		b.WriteString("// ErrNotImplemented 表示业务尚未实现。\n")
		b.WriteString("// 生成的空实现统一返回该错误，避免「看起来成功其实没做」。\n")
		b.WriteString("var ErrNotImplemented = errors.New(\"service: not implemented\")\n\n")
	}

	b.WriteString("// Service 是 " + group + " 分组的业务实现。\n")
	b.WriteString("type Service struct{}\n\n")
	b.WriteString("// New 构造业务实例。\n")
	b.WriteString("func New() *Service { return &Service{} }\n\n")

	for _, cmd := range in {
		if cmd.HasReply {
			fmt.Fprintf(&b, "// %s TODO: 实现业务。\n", cmd.Name)
			fmt.Fprintf(&b, "func (s *Service) %s(ctx context.Context, %s) (*pb.%s, error) {\n",
				cmd.Name, reqParam(cmd), localType(p, cmd.ResType))
			fmt.Fprintf(&b, "\treturn nil, fmt.Errorf(\"%s: %%w\", ErrNotImplemented)\n", cmd.Name)
			b.WriteString("}\n\n")
			continue
		}
		fmt.Fprintf(&b, "// %s TODO: 实现业务。\n", cmd.Name)
		fmt.Fprintf(&b, "func (s *Service) %s(ctx context.Context, %s) error {\n", cmd.Name, reqParam(cmd))
		fmt.Fprintf(&b, "\treturn fmt.Errorf(\"%s: %%w\", ErrNotImplemented)\n", cmd.Name)
		b.WriteString("}\n\n")
	}
	return b.String()
}

// renderAPIInterface 生成 api.go：对外接口 + impler 组合各 group 控制器。
// renderAPIInterface 生成 api.go：对外接口暴露各分组的业务 Service。
//
// 暴露 Service 而非 Controller：跨服调用要的是业务能力，
// 控制器只是协议入口，不应成为对外契约的一部分。
func renderAPIInterface(p *Protocol, role, appPkg, appImport string, groups []string) string {
	var b strings.Builder
	b.WriteString(generatedHeader())
	b.WriteString("// 本文件是本 app 对外的契约：上方为接口，下方为组合各分组业务实现的 impler。\n\n")
	fmt.Fprintf(&b, "package %s\n\n", appPkg)
	b.WriteString("import (\n")
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t%sSvc %q\n", low, appImport+"/service/"+low)
	}
	b.WriteString(")\n\n")

	b.WriteString("// API 是本 app 对外暴露的业务能力。\n")
	b.WriteString("type API interface {\n")
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t// Group%s 返回 %s 分组的业务实现。\n", goExported(g), g)
		fmt.Fprintf(&b, "\tGroup%s() *%sSvc.Service\n", goExported(g), low)
	}
	b.WriteString("}\n\n")

	b.WriteString("// impler 组合全部分组业务实现。\n")
	b.WriteString("type impler struct {\n")
	for _, g := range groups {
		fmt.Fprintf(&b, "\t%s *%sSvc.Service\n", strings.ToLower(g), strings.ToLower(g))
	}
	b.WriteString("}\n\n")
	b.WriteString("var _ API = (*impler)(nil)\n\n")
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "func (i *impler) Group%s() *%sSvc.Service { return i.%s }\n", goExported(g), low, low)
	}
	b.WriteString("\n")
	return b.String()
}

// renderAppGen 生成 app_gen.go：构造各分组 service 与 controller、组装 api、注册路由。
func renderAppGen(p *Protocol, role, appPkg, appImport string, groups, withCtl []string, protoImport string) string {
	var b strings.Builder
	b.WriteString(generatedHeader())
	b.WriteString("// 本文件是机械装配代码，随 group 增删自动更新；不要手改。\n\n")
	fmt.Fprintf(&b, "package %s\n\n", appPkg)

	b.WriteString("import (\n")
	if len(withCtl) > 0 {
		b.WriteString("\t\"fmt\"\n\n")
	}
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/interaction\"\n")
	b.WriteString("\t\"github.com/lucas-sw/prism/pkg/session\"\n")
	for _, g := range withCtl {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t%sCtl %q\n", low, appImport+"/controller/"+low)
	}
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t%sSvc %q\n", low, appImport+"/service/"+low)
	}
	b.WriteString(")\n\n")

	b.WriteString("// Build 构造全部分组的业务实现与控制器，并组装 API。\n")
	b.WriteString("//\n// 供同包的 bootstrap 调用；导出是因为 bootstrap 是其子包。\n")
	b.WriteString("func Build() (API, map[uint32]interaction.Handler, error) {\n")
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t%sService := %sSvc.New()\n", low, low)
	}
	for _, g := range withCtl {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t%sController := %sCtl.New(%sService)\n", low, low, low)
	}
	b.WriteString("\n\tapi := &impler{\n")
	for _, g := range groups {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\t\t%s: %sService,\n", low, low)
	}
	b.WriteString("\t}\n\n")

	b.WriteString("\thandlers := map[uint32]interaction.Handler{}\n")
	if len(withCtl) > 0 {
		b.WriteString("\tregister := func(cmd uint32, h interaction.Handler) error {\n")
		b.WriteString("\t\tif _, dup := handlers[cmd]; dup {\n")
		b.WriteString("\t\t\treturn fmt.Errorf(\"duplicate handler for 0x%02X\", cmd)\n")
		b.WriteString("\t\t}\n")
		b.WriteString("\t\thandlers[cmd] = h\n")
		b.WriteString("\t\treturn nil\n")
		b.WriteString("\t}\n")
	}
	for _, g := range withCtl {
		low := strings.ToLower(g)
		fmt.Fprintf(&b, "\tfor cmd, h := range %sController.Handlers() {\n", low)
		b.WriteString("\t\tif err := register(cmd, h); err != nil {\n")
		b.WriteString("\t\t\treturn nil, nil, err\n\t\t}\n\t}\n")
	}
	b.WriteString("\n\treturn api, handlers, nil\n}\n")
	renderEnvelopeAccessor(&b, p)
	return b.String()
}

// renderEnvelopeAccessor 生成 assembly 注入信封所需的访问函数。
//
// 未配置 [envelope] 时返回 nil，运行期沿用既有 Frame/Cmd/Seq 路径。
func renderEnvelopeAccessor(b *strings.Builder, p *Protocol) {
	b.WriteString("\n// EnvelopeCodec 返回本 app 的信封编解码器。\n")
	b.WriteString("//\n// 未配置 [envelope] 时返回 nil，运行期保持既有收发格式。\n")
	b.WriteString("func EnvelopeCodec() session.EnvelopeCodec {\n")
	// 生成物实现的是 HeaderCodec（只处理头），
	// 组合成 EnvelopeCodec 交给会话层使用。
	switch {
	case len(p.Envelope.BinaryHeader) > 0:
		b.WriteString("\treturn session.NewEnvelopePipeline(BinaryHeaderCodec{}, nil)\n")
	case p.Envelope.Message != "":
		fmt.Fprintf(b, "\treturn session.NewEnvelopePipeline(%sHeaderCodec{}, nil)\n", p.Envelope.Message)
	default:
		b.WriteString("\treturn nil\n")
	}
	b.WriteString("}\n")
}

func generatedHeader() string {
	return Marker + "\n\n"
}

// genLayers 把四层产物落盘。
//
// 写入策略：
//   - controller/<group>、api.go、app_gen.go 每次覆盖（生成器所有）
//   - service/<group> 仅首次创建（用户所有）
func genLayers(p *Protocol, roles []string, outDir string, opts GenOptions, verbose bool) error {
	if len(roles) != 1 {
		return fmt.Errorf("[gen:layers] 四层生成需要唯一 role，实际 %v -> Hint: 一个 app 只对应一种 type", roles)
	}
	role := roles[0]
	appPkg := opts.AppName
	if appPkg == "" {
		return fmt.Errorf("[gen:layers] 缺少 app 名 -> Hint: 用 -app 指定输出包名")
	}
	// 目录名可能含 _ 或 -，Go 包名必须合法：统一转小写并去掉分隔符。
	goPkg := opts.AppPackage
	if goPkg == "" {
		goPkg = sanitizePkgName(appPkg)
	}
	// import 路径用目录名，package 声明用合法包名（两者可能不同）。
	protoImport := opts.ProtoImport
	if protoImport == "" {
		return fmt.Errorf("[gen:layers] 缺少协议包 import 路径 -> Hint: 用 -proto-import 指定")
	}

	// 四层目录落 apps/<app>/internal/：controller、service、生成物与装配壳同属一个包树。
	appImport := opts.Module + "/apps/" + appPkg + "/internal"
	msgImport := opts.APIMsgImport
	if msgImport == "" {
		msgImport = protoImport
	}
	msgPkg := opts.APIMsgAlias
	if msgPkg == "" {
		msgPkg = p.PkgName
	}
	a := buildGroupArtifacts(p, role, goPkg, appImport, protoImport, msgImport, msgPkg)

	// 信封适配器：配置了 [envelope] 才生成真实 codec，否则生成说明常量。
	// 消息包的 import 与包名：信封适配器直接读写 pb.Packet，必须指向消息包本身，
	// 而不是胶水子包。
	switch {
	case len(p.Envelope.BinaryHeader) > 0:
		// 二进制头：纯字节布局，不涉及 protobuf。
		a.Generated["envelope_gen.go"] = renderBinaryHeaderGen(p, goPkg)
	case p.Envelope.Message != "":
		a.Generated["envelope_gen.go"] = renderEnvelopeGen(p, goPkg, msgImport, msgPkg)
	default:
		a.Generated["envelope_gen.go"] = renderEnvelopeFallback(goPkg)
	}

	// 传输外壳：仅在 [transport] 显式配置时生成，避免改变既有工程产物。
	if p.Transport.Kind != "" || len(p.Transport.Magic) > 0 ||
		len(p.Transport.Tail) > 0 || p.Transport.CmdInProtobuf {
		a.Generated["transport_gen.go"] = renderTransportGen(p, goPkg)
	}

	// 出站代理：业务侧发协议的强类型入口，按 group 生成 Out 句柄。
	// 落 outbound/<group>/outbound.go，与 controller 对称。
	for _, g := range p.groups(role) {
		outCmds := p.commandsFor(role, "out-initiate", g)
		if len(outCmds) == 0 && len(p.periodicFor(role, g)) == 0 {
			continue
		}
		a.Generated[filepath.Join("outbound", strings.ToLower(g), "outbound.go")] =
			renderOutbound(p, role, g, protoImport)
	}

	for _, name := range sortedNames(a.Generated) {
		if _, err := WriteGenerated(filepath.Join(outDir, name), []byte(a.Generated[name])); err != nil {
			return err
		}
	}
	for _, name := range sortedNames(a.Skeletons) {
		if _, err := WriteSkeleton(filepath.Join(outDir, name), []byte(a.Skeletons[name])); err != nil {
			return err
		}
	}
	if verbose {
		fmt.Printf("[prism] %s(%s): %d 个生成文件、%d 个骨架\n", appPkg, role, len(a.Generated), len(a.Skeletons))
	}
	return nil
}

// renderOutbound 生成 outbound/<group>/outbound.go：
// 业务侧发起命令的强类型入口，避免业务层直接拼 pb 消息与句柄名。
func renderOutbound(p *Protocol, role, group, protoImport string) string {
	pkg := strings.ToLower(group)
	var b strings.Builder
	b.WriteString(generatedHeader())
	fmt.Fprintf(&b, "// Package %s 是 %s 端的 %s 分组出站入口：业务在此发起命令。\n", pkg, role, group)
	b.WriteString("// 由 prism gen 生成，请勿手改。\n")
	fmt.Fprintf(&b, "package %s\n\n", pkg)
	b.WriteString("import (\n\t\"context\"\n\n")
	fmt.Fprintf(&b, "\tpb %q\n", protoImport)
	b.WriteString(")\n\n")

	outType := "ServerService"
	if role == "client" {
		outType = "ClientService"
	}
	b.WriteString("// Out 是本分组的出站句柄。\n")
	fmt.Fprintf(&b, "type Out struct {\n\tout pb.%s\n}\n\n", outType)
	fmt.Fprintf(&b, "// New 包装协议出站句柄。\nfunc New(out pb.%s) *Out { return &Out{out: out} }\n\n", outType)

	for _, c := range p.commandsFor(role, "out-initiate", group) {
		if c.NoReply {
			fmt.Fprintf(&b, "// %s 发送单向通知 %s（0x%02X）。\n", c.Name, c.Name, c.Code)
			fmt.Fprintf(&b, "func (o *Out) %s(ctx context.Context, req *pb.%s) error {\n\treturn o.out.%s().%s(ctx, req)\n}\n\n",
				c.Name, c.Name, goExported(group), c.Name)
			continue
		}
		fmt.Fprintf(&b, "// %s 发送 %s（0x%02X）并等待应答。\n", c.Name, c.Name, c.Code)
		fmt.Fprintf(&b, "func (o *Out) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n\treturn o.out.%s().%s(ctx, req)\n}\n\n",
			c.Name, c.Name, c.ResType, goExported(group), c.Name)
	}
	return b.String()
}

// sortedNames 返回 map 的键并按字典序排序，保证产物顺序稳定。
func sortedNames(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// sanitizePkgName 把目录名转成合法的 Go 包名（ogcp_backup -> ogcpbackup）。
func sanitizePkgName(s string) string {
	s = strings.ToLower(s)
	s = strings.ReplaceAll(s, "_", "")
	s = strings.ReplaceAll(s, "-", "")
	return s
}
