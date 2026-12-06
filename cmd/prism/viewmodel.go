package main

import (
	"path/filepath"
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
type appVM struct {
	Module, Svc, Pkg, ProtoPath, ProtoPkg, OutType string
}

// controllerVM 渲染 apps/<svc>/controller/controller.go。
type controllerVM struct {
	Module, Svc, ProtoPath, ProtoPkg, OutType string
	Server                                    bool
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
	Module                            string
	Name, Role, Var, SvcPkg, ProtoPkg string
	FieldName, TypeName               string
	Server, Cache, API, Fatal         bool
}

// runVM 渲染 internal/gen/app/run.go。
type runVM struct {
	Module           string
	HasCache         bool
	NeedsInteraction bool
	Protos           []importVM
	Services         []serviceRunVM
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
	return protoVM{Module: proj.Module, Name: name, Pkg: strings.ToLower(name)}
}

// newTomlVM 构造默认契约视图。
func newTomlVM(proj *Project, name, role string, cache bool, addr string) tomlVM {
	if addr == "" {
		addr = "127.0.0.1:19000"
	}
	return tomlVM{
		Module: proj.Module, Name: name, Pkg: strings.ToLower(name), Role: role,
		Addr: addr, Cache: cache, Client: role == "client",
	}
}

// newAppVM 构造 app.go 视图。
func newAppVM(proj *Project, s Service) appVM {
	spec, _ := proj.ProtoByName(s.Proto)
	return appVM{
		Module: proj.Module, Svc: s.Name, Pkg: pkgOf(s.Name),
		ProtoPath: s.Proto, ProtoPkg: spec.PkgName, OutType: outTypeOf(s.Role),
	}
}

// newControllerVM 构造 controller.go 视图。
func newControllerVM(proj *Project, s Service) controllerVM {
	spec, _ := proj.ProtoByName(s.Proto)
	return controllerVM{
		Module: proj.Module, Svc: s.Name, ProtoPath: s.Proto,
		ProtoPkg: spec.PkgName, OutType: outTypeOf(s.Role), Server: s.Role == "server",
	}
}

// newPrismVM 构造 internal/gen/p/prism.go 视图。
func newPrismVM(proj *Project, apiSet map[string]bool) prismVM {
	vm := prismVM{HasCache: hasCache(proj)}
	for _, p := range proj.Protos {
		vm.Protos = append(vm.Protos, importVM{
			PkgName: p.PkgName, ImportPath: proj.Module + "/apps/" + p.Name + "/proto",
		})
	}
	for _, s := range sortedServices(proj) {
		spec, _ := proj.ProtoByName(s.Proto)
		h := handleVM{
			Svc: s.Name, FieldName: goExported(s.Name), VarName: s.SvcVar(),
			TypeName: s.HandleType(), PkgName: spec.PkgName,
			OutType: outTypeOf(s.Role), Cache: s.Cache, API: apiSet[s.Name],
		}
		if h.API {
			h.APIPkg = pkgOf(s.Name) + "api"
			vm.APIs = append(vm.APIs, importVM{
				PkgName: h.APIPkg, ImportPath: proj.Module + "/apps/" + s.Name + "/api",
			})
		}
		vm.Handles = append(vm.Handles, h)
	}
	return vm
}

// newRunVM 构造 internal/gen/app/run.go 视图。
func newRunVM(proj *Project, apiSet map[string]bool) runVM {
	vm := runVM{Module: proj.Module, HasCache: hasCache(proj), NeedsInteraction: true}
	for _, p := range proj.Protos {
		vm.Protos = append(vm.Protos, importVM{
			PkgName: p.PkgName, ImportPath: proj.Module + "/apps/" + p.Name + "/proto",
		})
	}
	for _, s := range sortedServices(proj) {
		spec, _ := proj.ProtoByName(s.Proto)
		vm.Services = append(vm.Services, serviceRunVM{
			Module: proj.Module,
			Name:   s.Name, Role: s.Role, Var: "r" + goExported(s.Name),
			SvcPkg: "svc" + goExported(s.Name), ProtoPkg: spec.PkgName,
			FieldName: goExported(s.Name), TypeName: s.HandleType(),
			Server: s.Role == "server", Cache: s.Cache,
			API: apiSet[s.Name], Fatal: s.Role == "server",
		})
	}
	return vm
}

// outTypeOf 返回角色对应的生成服务接口名。
func outTypeOf(role string) string {
	if role == "client" {
		return "ClientService"
	}
	return "ServerService"
}
