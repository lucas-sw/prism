package main

import (
	"path/filepath"
	"sort"
	"strings"
)

// mainVM 渲染 main.go。
type mainVM struct{ Module string }

// commonVM 渲染 internal/common/*。
type commonVM struct{ Name string }

// protoVM 渲染默认 .proto。
type protoVM struct{ Module, Name, Pkg string }

// tomlVM 渲染默认服务契约。
type tomlVM struct {
	Module, Name, Pkg, Role, Addr string
	Cache, Client                 bool
}

// appVM 渲染 apps/<svc>/app.go。
// appMainVM 是 apps/<app>/main.go 模板的视图。
type appMainVM struct {
	Module string
	Svc    string
}

type appVM struct {
	Module, Svc, Pkg, ProtoPath, ProtoPkg, ProtoImport, OutType string
	// MsgImport/MsgPkg 非空表示胶水在子包：消息类型需从消息包导入。
	MsgImport, MsgPkg string
	// AppPkg 是本 app 的 Go 包名（app_gen.go / api.go 所在包）。
	AppPkg string
	// SvcVar 是门面里的服务句柄变量名，如 SvcDcpsClient。
	SvcVar string
	// Login 非空表示本端需要主动发起登录（client 且协议声明了 bind_field）。
	Login *loginVM
	// Periodic 是契约声明了 periodic 的本端命令（需要 Build<Cmd> 钩子）。
	Periodic []periodicVM
}

// loginVM 描述首次生成的默认登录触发。
type loginVM struct {
	// Group 是登录命令所在分组（小写，用于 service/<group>）。
	Group string
	// GroupGo 是出站句柄访问器名，如 Session（Out.Session()）。
	GroupGo string
	// ReqType 是登录请求消息名，如 LoginReq。
	ReqType string
	// ResType 是登录应答消息名，如 LoginRes。
	ResType string
	// BindField 是契约声明的身份字段名（proto 原名），用于注释说明。
	BindField string
}

// importVM 是生成代码中的一个 import。
type importVM struct{ PkgName, ImportPath string }

// handleVM 是 p 层的一个服务句柄。
type handleVM struct {
	Svc, FieldName, VarName, TypeName string
	PkgName, OutType, APIPkg          string
	Cache, API                        bool
}

// prismVM 渲染 internal/gen/p/prism.go。
type prismVM struct {
	HasCache bool
	Protos   []importVM
	APIs     []importVM
	Handles  []handleVM
}

// serviceRunVM 是 run.go 中单个服务的装配片段。
type serviceRunVM struct {
	Module                                    string
	Name, Role, Var, SvcPkg, ProtoPkg, AppPkg string
	HasTransport                              bool
	FieldName, TypeName                       string
	Server, Cache, API, Fatal                 bool
	// Online 为 true 表示需要接通 OnOnline/OnOffline（client 端）。
	Online bool
	// Periodic 非空表示该服务有周期命令，需要注册调度任务。
	Periodic []periodicVM
	// SvcVar 是门面里的服务句柄变量名，如 SvcDcpsClient。
	SvcVar string
}

// periodicVM 是一条周期命令的调度信息。
type periodicVM struct {
	Cmd     uint32
	ReqType string
	Group   string
	GroupGo string
}

// runVM 渲染 internal/gen/app/run.go。
type runVM struct {
	Module string
	// App 是本 app 名：bootstrap 通过 <module>/apps/<App>/internal 引用同包装配壳。
	App              string
	AppPkg           string
	HasCache         bool
	NeedsInteraction bool
	// ConfigsMode 为 true 时运行期配置取自契约，不再依赖 prism.toml。
	ConfigsMode bool
	// Defaults 是契约推导出的各服务默认运行期配置。
	Defaults []serviceDefaultVM
	Protos   []importVM
	Services []serviceRunVM
}

// serviceDefaultVM 是一个服务的契约默认值。
type serviceDefaultVM struct {
	Name     string
	Addr     string
	ClientID string
}

// pkgOf 返回服务的 Go 包名（去下划线）。
func pkgOf(name string) string { return pkgNameOf(name) }

// newMainVM 构造 main.go 视图。
func newMainVM(proj *Project) mainVM { return mainVM{Module: proj.Module} }

// newCommonVM 构造 internal/common 视图。
func newCommonVM(proj *Project) commonVM {
	return commonVM{Name: filepath.Base(proj.Module)}
}

// newProtoVM 构造默认协议视图。
func newProtoVM(proj *Project, name string) protoVM {
	return protoVM{Module: proj.Module, Name: name, Pkg: pkgNameOf(name)}
}

// newTomlVM 构造默认契约视图。
func newTomlVM(proj *Project, name, role string, cache bool, addr string) tomlVM {
	if addr == "" {
		addr = "127.0.0.1:19000"
	}
	return tomlVM{
		Module: proj.Module, Name: name, Pkg: pkgNameOf(name), Role: role,
		Addr: addr, Cache: cache, Client: role == "client",
	}
}

// newAppVM 构造 app.go 视图。
func newAppVM(proj *Project, s Service) appVM {
	ref := proj.ProtoRefOf(s)
	vm := appVM{
		Module: proj.Module, Svc: s.Name, Pkg: pkgOf(s.Name),
		ProtoPath:   strings.TrimSuffix(strings.TrimPrefix(ref.Dir, "apps/"), "/proto"),
		ProtoImport: ref.ImportPath,
		MsgImport:   ref.MsgImport,
		MsgPkg:      ref.MsgPkg,
		ProtoPkg:    ref.PkgName, OutType: outTypeOf(s.Role),
		AppPkg: appPkgName(filepath.Join(proj.Root, "apps", s.Name, "internal"), s.Name),
		SvcVar: s.SvcVar(),
	}
	// 只有 client 端需要主动登录：server 侧由框架的 LoginCmd/BindKey 受理。
	if s.Role == "client" {
		vm.Login = findLoginCommand(proj, s)
	}
	vm.Periodic = periodicCommandsOf(proj, s)
	return vm
}

// findLoginCommand 在契约里查找本端发起的登录命令（bind_field 非空且 initiator 为本端）。
func findLoginCommand(proj *Project, s Service) *loginVM {
	for _, p := range proj.Protos {
		if p.Name != s.Proto || p.Route == nil {
			continue
		}
		for _, c := range p.Route.Commands {
			if c.BindField == "" || c.Initiator != s.Role {
				continue
			}
			return &loginVM{
				Group: pkgNameOf(c.Group), GroupGo: goExported(c.Group), ReqType: c.ReqMsg,
				ResType: c.RespMsg, BindField: c.BindField,
			}
		}
	}
	return nil
}

// newAppMainVM 构造 apps/<app>/main.go 的视图：极薄入口，只调 bootstrap.Run。
func newAppMainVM(proj *Project, s Service) appMainVM {
	return appMainVM{Module: proj.Module, Svc: s.Name}
}

// newPrismVM 构造 internal/gen/p/prism.go 视图。
func newPrismVM(proj *Project, apiSet map[string]bool) prismVM {
	return newPrismVMFor(proj, apiSet, proj.AppName())
}

// newPrismVMFor 为指定 app 构造门面视图：只持有本 app 的 Out 句柄，
// 跨 app 的能力必须经 apps/<other>/internal 的 api，否则违反隔离红线。
func newPrismVMFor(proj *Project, apiSet map[string]bool, app string) prismVM {
	vm := prismVM{}
	for _, s := range proj.Services {
		if s.Name == app && s.Cache {
			vm.HasCache = true
		}
	}
	seen := map[string]bool{}
	addImport := func(pkgName, importPath string, into *[]importVM) {
		if seen[importPath] {
			return
		}
		seen[importPath] = true
		*into = append(*into, importVM{PkgName: pkgName, ImportPath: importPath})
	}
	for _, s := range sortedServices(proj) {
		if s.Name != app {
			continue
		}
		ref := proj.ProtoRefOf(s)
		addImport(ref.PkgName, ref.ImportPath, &vm.Protos)
	}
	for _, s := range sortedServices(proj) {
		if s.Name != app {
			// 跨 app：只暴露它声明的 api 契约（强类型能力，不含 Out 句柄）。
			if !apiSet[s.Name] {
				continue
			}
			pkg := pkgOf(s.Name)
			vm.APIs = append(vm.APIs, importVM{
				PkgName: pkg, ImportPath: proj.Module + "/apps/" + s.Name + "/api",
			})
			vm.Handles = append(vm.Handles, handleVM{
				Svc: s.Name, FieldName: goExported(s.Name), VarName: s.SvcVar(),
				TypeName: s.HandleType(), API: true, APIPkg: pkg,
			})
			continue
		}
		ref := proj.ProtoRefOf(s)
		h := handleVM{
			Svc: s.Name, FieldName: goExported(s.Name), VarName: s.SvcVar(),
			TypeName: s.HandleType(), PkgName: ref.PkgName,
			OutType: outTypeOf(s.Role), Cache: s.Cache, API: apiSet[s.Name],
		}
		// 自身 app 的 API 由 bootstrap 直接持有 impler，门面不重复暴露，
		// 否则 apps/<app>/internal/gen/p 会 import 自己的父包形成循环依赖。
		h.API = false
		vm.Handles = append(vm.Handles, h)
	}
	return vm
}

// newRunVM 构造 internal/gen/app/run.go 视图。
// newRunVMFor 为指定 app 构造 bootstrap 视图：只装配该 app。
func newRunVMFor(proj *Project, apiSet map[string]bool, app string) runVM {
	vm := newRunVM(proj, apiSet)
	vm.App = app
	vm.AppPkg = appPkgName(filepath.Join(proj.Root, "apps", app, "internal"), app)
	vm.Defaults = nil
	vm.Protos = nil
	vm.Services = nil
	vm.HasCache = false
	seen := map[string]bool{}
	addImport := func(pkgName, importPath string, into *[]importVM) {
		if seen[importPath] {
			return
		}
		seen[importPath] = true
		*into = append(*into, importVM{PkgName: pkgName, ImportPath: importPath})
	}
	for _, s := range sortedServices(proj) {
		if s.Name != app {
			continue
		}
		if proj.ConfigsMode {
			vm.Defaults = append(vm.Defaults, serviceDefaultVM{Name: s.Name, Addr: s.Addr, ClientID: s.Name + "-001"})
		}
		ref := proj.ProtoRefOf(s)
		addImport(ref.PkgName, ref.ImportPath, &vm.Protos)
		if s.Cache {
			vm.HasCache = true
		}
		vm.Services = append(vm.Services, serviceRunVM{
			Module: proj.Module,
			Name:   s.Name, Role: s.Role, Var: "r" + goExported(s.Name),
			SvcPkg: "svc" + goExported(s.Name), ProtoPkg: ref.PkgName,
			AppPkg:    vm.AppPkg,
			FieldName: goExported(s.Name), TypeName: s.HandleType(),
			Server: s.Role == "server", Cache: s.Cache,
			HasTransport: projHasTransport(proj, s.Proto),
			API:          apiSet[s.Name], Fatal: s.Role == "server",
			Online:   s.Role == "client",
			Periodic: periodicCommandsOf(proj, s),
			SvcVar:   s.SvcVar(),
		})
	}
	return vm
}

func newRunVM(proj *Project, apiSet map[string]bool) runVM {
	vm := runVM{
		Module: proj.Module, App: proj.AppName(),
		AppPkg:   appPkgName(filepath.Join(proj.Root, "apps", proj.AppName(), "internal"), proj.AppName()),
		HasCache: hasCache(proj), NeedsInteraction: true,
		ConfigsMode: proj.ConfigsMode,
	}
	// 一个二进制只装配一个 app：bootstrap 只构建本 app。
	own := proj.AppName()
	if proj.ConfigsMode {
		for _, s := range sortedServices(proj) {
			if s.Name != own {
				continue
			}
			vm.Defaults = append(vm.Defaults, serviceDefaultVM{
				Name: s.Name, Addr: s.Addr, ClientID: s.Name + "-001",
			})
		}
	}
	seen := map[string]bool{}
	addImport := func(pkgName, importPath string) {
		if seen[importPath] {
			return
		}
		seen[importPath] = true
		vm.Protos = append(vm.Protos, importVM{PkgName: pkgName, ImportPath: importPath})
	}
	for _, s := range sortedServices(proj) {
		if s.Name != own {
			continue
		}
		ref := proj.ProtoRefOf(s)
		addImport(ref.PkgName, ref.ImportPath)
	}

	for _, s := range sortedServices(proj) {
		if s.Name != own {
			continue
		}
		ref := proj.ProtoRefOf(s)
		vm.Services = append(vm.Services, serviceRunVM{
			Module: proj.Module,
			Name:   s.Name, Role: s.Role, Var: "r" + goExported(s.Name),
			SvcPkg: "svc" + goExported(s.Name), ProtoPkg: ref.PkgName,
			AppPkg:    appPkgName(filepath.Join(proj.Root, "apps", s.Name, "internal"), s.Name),
			FieldName: goExported(s.Name), TypeName: s.HandleType(),
			Server: s.Role == "server", Cache: s.Cache,
			HasTransport: projHasTransport(proj, s.Proto),
			API:          apiSet[s.Name], Fatal: s.Role == "server",
		})
	}
	return vm
}

// periodicCommandsOf 返回本端契约里声明了 periodic 的命令（按命令号排序）。
func periodicCommandsOf(proj *Project, s Service) []periodicVM {
	for _, p := range proj.Protos {
		if p.Name != s.Proto || p.Route == nil {
			continue
		}
		var out []periodicVM
		for _, c := range p.Route.Commands {
			if c.Periodic == "" || c.Initiator != s.Role || c.NoReply {
				continue
			}
			out = append(out, periodicVM{
				Cmd: c.ReqCmd, ReqType: c.ReqMsg,
				Group: pkgNameOf(c.Group), GroupGo: goExported(c.Group),
			})
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Cmd < out[j].Cmd })
		return out
	}
	return nil
}

// outTypeOf 返回角色对应的生成服务接口名。
func outTypeOf(role string) string {
	if role == "client" {
		return "ClientService"
	}
	return "ServerService"
}

// protoImportOf 返回协议产物包的完整 import 路径。
//
// 支持两种布局：configs 模式落 protocol/<proto>，
// 旧布局落 apps/<proto>/proto。
func protoImportOf(proj *Project, p Proto) string {
	if p.ProtoDir == "" {
		return proj.Module + "/apps/" + p.Name + "/proto"
	}
	dir := filepath.ToSlash(p.ProtoDir)
	if rel, err := filepath.Rel(proj.Root, p.ProtoDir); err == nil {
		dir = filepath.ToSlash(rel)
	}
	return proj.Module + "/" + dir
}

// projHasTransport 判断该协议是否声明了 [transport]。
func projHasTransport(proj *Project, protoName string) bool {
	for _, p := range proj.Protos {
		if p.Name != protoName {
			continue
		}
		t := p.Transport
		return t.Kind != "" || len(t.Magic) > 0 || len(t.Tail) > 0 || t.CmdInProtobuf
	}
	return false
}
