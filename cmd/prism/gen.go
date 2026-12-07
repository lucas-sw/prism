package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/lucas-sw/prism/internal/gen"
)

// generate 是 gen 命令的编排入口。
//
// 唯一输入是 contracts/<group>/ 下的契约：
//   - 消息代码落 internal/pb/<group>/（package <group>pb）
//   - 服务按契约推导出的 app 名落 apps/<app>/
//
// 没有旧的 apps/ 扫描兜底，也不再向 protocol/ 写任何 .toml。
func generate(root string, verbose bool) error {
	proj, err := projectForGen(root, verbose)
	if err != nil {
		return err
	}
	if len(proj.Protos) == 0 {
		return errors.New("未找到协议：请在 contracts/<group>/ 下放置契约")
	}
	if verbose {
		fmt.Printf("[prism] module=%s protos=%d services=%d\n", proj.Module, len(proj.Protos), len(proj.Services))
	}

	// ① 协议胶水：apps/<proto>/proto/（含派生角色的角色专属胶水）
	for _, p := range proj.Protos {
		if err := genProtoAPIs(proj, p, verbose); err != nil {
			return err
		}
	}

	// ② 四层目录：apps/<app>/{controller/<group>,service/<group>,api.go,app_gen.go}
	if err := genAppLayers(proj, verbose); err != nil {
		return err
	}

	// ③ 跨服契约感知：apps/<svc>/api/*.go 中是否存在 type API interface
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		return err
	}

	// ④ 装配层（100% 生成）：internal/gen/{p,app}
	if err := writeNamespace(proj, apiSet); err != nil {
		return err
	}

	// ⑤ 脚手架补全（仅首次）：main.go / internal/common / apps/*/app.go / controller
	if err := ensureScaffold(proj); err != nil {
		return err
	}
	warnOrphanApps(proj)

	// ⑥ 隔离红线
	violations, err := checkIsolation(proj.Root)
	if err != nil {
		return err
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, "✗", v)
		}
		return fmt.Errorf("共 %d 处违反服务隔离红线", len(violations))
	}
	fmt.Printf("✓ 生成完成：%d 个协议、%d 个服务\n", len(proj.Protos), len(proj.Services))
	return nil
}

// writeNamespace 渲染 internal/gen 下的全局生成物。
func writeNamespace(proj *Project, apiSet map[string]bool) error {
	// 全局门面收进各 app 的 internal/gen/p：它持有本 app 的 Out 句柄，
	// 跨 app 只允许经 api 访问，放在根级会被隔离检查判为违规。
	for _, s := range sortedServices(proj) {
		src, err := render("prism.go.tmpl", newPrismVMFor(proj, apiSet, s.Name))
		if err != nil {
			return err
		}
		dir := filepath.Join(proj.Root, "apps", s.Name, "internal", "gen", "p")
		if err := writeIfChanged(filepath.Join(dir, "prism.go"), src); err != nil {
			return err
		}
	}
	// 装配入口：每个 app 一个 apps/<app>/internal/bootstrap/run.go。
	// 它必须与 controller/service/api 同处 apps/<app>/internal 包树，
	// 因为 Go 的 internal 可见性限制不允许根级包 import 它们。
	for _, s := range sortedServices(proj) {
		runSrc, err := render("run.go.tmpl", newRunVMFor(proj, apiSet, s.Name))
		if err != nil {
			return err
		}
		if err := writeIfChanged(filepath.Join(proj.Root, "apps", s.Name, "internal", "bootstrap", "run.go"), runSrc); err != nil {
			return err
		}
	}
	return nil
}

// ensureScaffold 补齐仅首次生成的脚手架文件。
func ensureScaffold(proj *Project) error {
	// 入口与装配壳落 apps/<app>/：main.go 极薄，只调用 internal/bootstrap。
	for _, s := range sortedServices(proj) {
		appDir := filepath.Join(proj.Root, "apps", s.Name)
		if err := writeGeneratedTemplate(filepath.Join(appDir, "main.go"), "app_main.go.tmpl", newAppMainVM(proj, s)); err != nil {
			return err
		}
		// app.go 是用户所有的生命周期壳：仅首次写入，之后不覆盖。
		if err := writeGeneratedTemplate(filepath.Join(appDir, "internal", "app.go"), "app.go.tmpl", newAppVM(proj, s)); err != nil {
			return err
		}
	}
	return nil
}

// genProtoAPIs 生成一个协议的胶水。
//
// 一份协议可能同时存在 server 与 client 两端：生成器一次接收全部 role，
// 把两端的胶水分别落到 protocol/<proto>/{server,client}/ 子包。
func genProtoAPIs(proj *Project, p Proto, verbose bool) error {
	fds, err := runProtoc(proj, p)
	if err != nil {
		return err
	}

	// 收集本协议出现的全部角色。
	roleSet := map[string]bool{}
	for _, s := range proj.Services {
		if s.Proto == p.Name {
			roleSet[s.Role] = true
		}
	}
	if len(roleSet) == 0 {
		roleSet[p.Role] = true
	}
	var roles []string
	for _, r := range []string{"server", "client"} {
		if roleSet[r] {
			roles = append(roles, r)
		}
	}

	apiFile := p.Name + "_prism.go"
	// 双端协议把胶水拆到 server/client 子包，此时必须 import 消息包；
	// 单端协议的胶水与消息同包，导入自己会形成 import cycle。
	msgImport, msgAlias := "", ""
	if len(roles) > 1 {
		msgImport, msgAlias = protoImportPath(proj, p.Name), p.PkgName
	}
	if err := runGen(proj, genArgs{
		Descriptor: fds, Route: p.Route, Role: strings.Join(roles, ","),
		Out: p.ProtoDir, APIPkg: p.PkgName, APIFile: apiFile, Verbose: verbose,
		MsgImport: msgImport, MsgAlias: msgAlias,
	}); err != nil {
		return fmt.Errorf("%s(%s): %w", p.Name, strings.Join(roles, ","), err)
	}
	if verbose {
		fmt.Printf("[prism] api %s(%s) -> %s/%s\n", p.Name, strings.Join(roles, "+"), p.ProtoDir, apiFile)
	}
	return nil
}

// runProtoc 调 protoc 产出 .pb.go，并把 FileDescriptorSet 直接读进内存。
//
// descriptor 文件只是 glibc 层的一次中转：写到 os.TempDir，
// 读完立刻删除，函数返回后磁盘上不再残留任何生成中间物。
func runProtoc(proj *Project, p Proto) (*descriptorpb.FileDescriptorSet, error) {
	if err := precheckProto(p); err != nil {
		return nil, err
	}

	descPath := filepath.Join(os.TempDir(), fmt.Sprintf("prism-%s-%d.desc", p.Name, os.Getpid()))
	defer func() { _ = os.Remove(descPath) }()

	// go_package 由 prism 统一决定为 <module>/internal/pb/<group>;<group>pb，
	// 通过 protoc 的 M 映射注入：契约里的 .proto 不必手写 option go_package，
	// 也不再受拼写/前缀错误影响。
	mapping := p.Name + ".proto=" + protoImportPath(proj, p.Name) + ";" + p.PkgName
	args := []string{
		"-I", filepath.Dir(p.ProtoFile),
		"--go_out=" + proj.Root,
		"--go_opt=module=" + proj.Module,
		"--go_opt=M" + mapping,
		"--descriptor_set_out=" + descPath,
		"--include_imports",
		p.ProtoFile,
	}
	if err := runCmd("protoc", args...); err != nil {
		return nil, fmt.Errorf("%s: protoc: %w", p.Name, err)
	}

	data, err := os.ReadFile(descPath)
	if err != nil {
		return nil, fmt.Errorf("[gen:descriptor] 读取 %s 失败: %w -> Hint: 检查临时目录是否可写", descPath, err)
	}
	fds := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(data, fds); err != nil {
		return nil, fmt.Errorf("[gen:descriptor] 解析 descriptor 失败: %w -> Hint: 确认 protoc 版本 >= 3.3", err)
	}
	return fds, nil
}

// runGen 进程内调用生成器：直接传入 descriptor 与内存中的 Route，
// 不再 exec 子进程、不再通过 route TOML 传参。
func runGen(proj *Project, a genArgs) error {
	opts := gen.GenOptions{
		DescriptorSet: a.Descriptor,
		Route:         a.Route,
		OnlyRole:      a.Role,
		OutDir:        a.Out,
		Module:        proj.Module,
		APIOnly:       true,
		APIPackage:    a.APIPkg,
		APIFile:       a.APIFile,
		APIMsgImport:  a.MsgImport,
		APIMsgAlias:   a.MsgAlias,
		Layers:        a.Layers,
		AppName:       a.AppName,
		AppPackage:    a.AppPackage,
		ProtoImport:   a.ProtoImport,
		Verbose:       a.Verbose,
	}
	return gen.RunGenWith(opts)
}

// genArgs 是一次进程内生成的参数。
type genArgs struct {
	Descriptor  *descriptorpb.FileDescriptorSet
	Route       *gen.Route
	Role, Out   string
	APIPkg      string
	APIFile     string
	MsgImport   string
	MsgAlias    string
	Layers      bool
	AppName     string
	AppPackage  string
	ProtoImport string
	Verbose     bool
}

// runCmd 执行命令并附带输出。
func runCmd(name string, args ...string) error {
	cmd := exec.Command(name, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%w\n%s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// warnOrphanApps 提示不再属于工程的服务目录（不删除用户代码）。
func warnOrphanApps(proj *Project) {
	entries, err := os.ReadDir(filepath.Join(proj.Root, "apps"))
	if err != nil {
		return
	}
	keep := map[string]bool{}
	for _, s := range proj.Services {
		keep[s.Name] = true
	}
	for _, e := range entries {
		if e.IsDir() && !keep[e.Name()] {
			fmt.Fprintf(os.Stderr, "⚠ 服务 %s 已不在工程中，保留 apps/%s 未删除\n", e.Name(), e.Name())
		}
	}
}

// genAppLayers 为每个服务生成四层目录。
func genAppLayers(proj *Project, verbose bool) error {
	for _, s := range sortedServices(proj) {
		var pr Proto
		found := false
		for _, p := range proj.Protos {
			if p.Name == s.Proto {
				pr, found = p, true
				break
			}
		}
		if !found {
			continue
		}
		fds, err := runProtoc(proj, pr)
		if err != nil {
			return err
		}
		err = runGen(proj, genArgs{
			Descriptor: fds,
			Route:      pr.Route,
			Role:       s.Role,
			// 四层目录落 apps/<app>/internal/，与 bootstrap/app.go 同属一个私有包树。
			Out:        filepath.Join(proj.Root, "apps", s.Name, "internal"),
			Layers:     true,
			AppName:    s.Name,
			AppPackage: appPkgName(filepath.Join(proj.Root, "apps", s.Name, "internal"), s.Name),
			// 四层生成的 controller 需要胶水包里的 Cmd* 常量与 Handler 接口；
			// 双端协议时胶水在子包，故用 ProtoRefOf 的结果。
			ProtoImport: proj.ProtoRefOf(Service{Name: s.Name, Proto: pr.Name, Role: s.Role}).ImportPath,
			// 信封适配器直接读写 pb.Packet，必须 import 消息包本身。
			MsgImport: protoImportOf(proj, pr),
			MsgAlias:  pr.PkgName,
			Verbose:   verbose,
		})
		if err != nil {
			return fmt.Errorf("%s: 四层生成: %w", s.Name, err)
		}
		if verbose {
			fmt.Printf("[prism] layers %s(%s) -> apps/%s/internal\n", s.Name, s.Role, s.Name)
		}
	}
	return nil
}

// appPkgName 取 app.go 中已有的 package 声明，保证生成文件与装配壳同包。
// app.go 缺失或未声明时回退到目录名的合法化形式。
func appPkgName(appDir, fallback string) string {
	data, err := os.ReadFile(filepath.Join(appDir, "app.go"))
	if err == nil {
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "package ") {
				if name := strings.TrimSpace(strings.TrimPrefix(line, "package ")); name != "" {
					return name
				}
			}
		}
	}
	s := strings.ToLower(fallback)
	s = strings.ReplaceAll(s, "_", "")
	return strings.ReplaceAll(s, "-", "")
}

// msgImportFor 在派生实例角色与基础协议相反时返回基础协议的消息包路径，
// 让生成器允许生成对侧角色；同角色或自有协议时返回空串。
func msgImportFor(proj *Project, pr Proto, s Service) string {
	if s.Name == pr.Name || s.Role == pr.Role {
		return ""
	}
	return proj.Module + "/apps/" + pr.Name + "/proto"
}

// projectForGen 读取 contracts/ 契约并构建生成输入。
//
// contracts/ 是唯一事实来源：旧版「扫描 apps/<svc>/proto」的兜底路径已移除，
// 没有契约就明确报错，而不是去猜目录结构。
func projectForGen(root string, verbose bool) (*Project, error) {
	cfgDir := filepath.Join(root, "contracts")
	if !dirExists(cfgDir) {
		return nil, fmt.Errorf("[gen:contracts] 未找到契约目录 %s -> Hint: 新建 contracts/<group>/ 并放入 <group>.proto 与 <group>.{server,client}.toml", cfgDir)
	}
	specs, err := loadAppSpecs(cfgDir)
	if err != nil {
		return nil, err
	}
	if len(specs) == 0 {
		return nil, fmt.Errorf("[gen:contracts] %s 下没有任何 .toml 契约 -> Hint: 至少写一份 <group>.server.toml", cfgDir)
	}
	if err := validateAppSpecs(specs); err != nil {
		return nil, err
	}
	proj, err := projectFromConfig(root, cfgDir)
	if err != nil {
		return nil, err
	}
	if verbose {
		fmt.Printf("[prism] 从 contracts/ 读取 %d 份契约\n", len(specs))
	}
	return proj, nil
}

// protoImportPath 返回某协议消息包的 import 路径：<module>/internal/pb/<group>。
func protoImportPath(proj *Project, group string) string {
	return proj.Module + "/internal/pb/" + group
}

// precheckProto 在调用 protoc 之前做最小检查。
//
// go_package 不再要求手写（由 --go_opt=M 注入），但 proto 必须可读。
func precheckProto(p Proto) error {
	if _, err := os.ReadFile(p.ProtoFile); err != nil {
		return fmt.Errorf("[gen:proto] 读取 %s 失败: %w -> Hint: 检查文件权限与路径", p.ProtoFile, err)
	}
	return nil
}
