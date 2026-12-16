package emitter_test

import (
	"strings"
	"testing"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/emitter"
	"github.com/lucas-sw/prism/internal/generate/ir"
	"github.com/lucas-sw/prism/internal/generate/sqlmodel"
)

// 本文件锁定重构后的生成目录布局：
//
//	app/common, app        用户可见
//	internal/boot, internal/pb     生成物（z_ 前缀）
//	services/<svc>/cache|httpproxy|db  每个工具一个包（声明才生成）
//	services/<svc>/db              *.sql → 表结构 + CRUD
//
// 任何一次路径调整都必须先改这里，避免「文档说一套、生成另一套」。

func fullFeatureProject(t *testing.T) *ir.Project {
	t.Helper()
	s := svc(ir.RoleServer, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Bind = "device_mac"
	login.Kind = ir.KindHandle
	pub := route("Report", ir.RoleClient, false, 0x02, 0x82)
	pub.Public = true
	s.Routes = []ir.Route{login, pub}
	s.Cache = ir.CacheSpec{Enabled: true, Shards: 4, TTL: 0, MaxEntries: 100}
	s.DB = ir.DBRef{Enabled: true}
	s.HTTPProxy = ir.HTTPProxySpec{
		Enabled: true, ListenAddr: "127.0.0.1:18080", CacheDir: "/tmp/x",
		MaxSizeMB: 64,
	}

	p := &ir.Project{
		Root:     t.TempDir(),
		Module:   "example.com/demo",
		Services: []ir.Service{s},
		Protos:   []string{"/p/echo.proto"},
		Facades: []ir.Facade{{
			Service: s.Name, Type: "API", NewAPIArgs: 1,
			Methods: []ir.Method{{Name: "Report", Params: "id string", Results: ""}},
		}},
		SQL: map[string][]sqlmodel.Table{
			s.Name: {{
				Name: "ota",
				PK:   "taskid",
				Columns: []sqlmodel.Column{
					{Name: "taskid", GoType: "string"},
					{Name: "version", GoType: "string"},
				},
			}},
		},
	}
	return p
}

// TestZGeneratedLayout：全特性工程的产物路径与包名。
func TestZGeneratedLayout(t *testing.T) {
	p := fullFeatureProject(t)
	skel := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": loginDescForLayout()}}, p)
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": loginDescForLayout()}}, p)
	facade := emit(t, emitter.FacadeEmitter{}, p)
	pbFiles := emit(t, emitter.PbEmitter{}, p)
	files := map[string]string{}
	for _, m := range []map[string]string{skel, boot, facade, pbFiles} {
		for k, v := range m {
			files[k] = v
		}
	}

	// 用户可见的两个目录
	for _, path := range []string{"app/common/log.go", "app/facade.go"} {
		if _, ok := files[path]; !ok {
			t.Fatalf("缺少用户可见产物 %s", path)
		}
	}

	// 生成物：internal 下且带 z_ 前缀
	for _, path := range []string{
		"internal/boot/z_boot.go",
		"internal/boot/echo_server/z_run.go",
		"internal/boot/echo_server/z_codec.go",
		"internal/boot/echo_server/z_bind.go",
		"internal/pb/echo/z_prism.go",
	} {
		if _, ok := files[path]; !ok {
			t.Fatalf("缺少生成物 %s", path)
		}
	}

	// services/<svc>：每个工具一个包 + db 表结构
	infra := map[string][]string{
		"services/echo_server/cache/cache.go":              {"package cache", "func Init(", "func Set[", "func Get[", "func GetOrSet["},
		"services/echo_server/cache/key.go":                {"package cache", "func ExampleKey"},
		"services/echo_server/cache/cmodel.go":             {"package cache", "type Example struct"},
		"services/echo_server/db/db.go":                    {"package db", "func Init(", "func DB()", "func Close()"},
		"services/echo_server/db/ota.go":                   {"package db", "type Ota struct"},
		"services/echo_server/db/migrations/migrations.go": {"package migrations"},
		"services/echo_server/httpproxy/httpproxy.go":      {"package httpproxy", "func Init(", "func Proxy()"},
	}
	for path, wants := range infra {
		src, ok := files[path]
		if !ok {
			t.Fatalf("缺少 %s", path)
		}
		assertParses(t, path, src)
		for _, want := range wants {
			if !strings.Contains(src, want) {
				t.Fatalf("%s 缺少 %q", path, want)
			}
		}
	}

	// 旧目录不应再出现
	for path := range files {
		if strings.Contains(path, "/store/") || strings.Contains(path, "/model/") {
			t.Fatalf("旧布局目录残留：%s", path)
		}
	}

	// 装配：infra 三个工具各自初始化，且没有旧的 store.Init
	run := files["internal/boot/echo_server/z_run.go"]
	for _, want := range []string{"cache.Init(", "db.Init(", "httpproxy.Init(fp, fp.BaseURL())", "wire.Cmd16"} {
		if !strings.Contains(run, want) {
			t.Fatalf("z_run.go 缺少 %q", want)
		}
	}
	if strings.Contains(run, "store.Init(") {
		t.Fatal("z_run.go 仍在使用旧的 store.Init")
	}
}

// TestZLayoutDeclaredOnly：没声明的工具不生成文件、也不被 import。
func TestZLayoutDeclaredOnly(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Root: t.TempDir(), Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	for path := range files {
		if strings.Contains(path, "/infra/") || strings.Contains(path, "/db/") {
			t.Fatalf("未声明工具时不应生成 %s", path)
		}
	}
	if strings.Contains(boot["internal/boot/echo_server/z_run.go"], "/infra\"") {
		t.Fatal("未声明工具时 z_run.go 不应 import infra")
	}
}

// loginDescForLayout 是带登录与上报消息的协议描述。
func loginDescForLayout() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq":  {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns":  {Name: "LoginAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
			"ReportReq": {Name: "ReportReq", Fields: []codec.Field{{Name: "text", Number: 1, Type: "STRING"}}},
			"ReportAns": {Name: "ReportAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
		},
	}
}
