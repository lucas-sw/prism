package emitter_test

import (
	"strings"
	"testing"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/emitter"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件锁定 [fileproxy] 的「用户可写」出口：
// 契约启用后，业务必须能从 store 拿到代理实例并拼下载地址。
//
// 回归背景：代理实例原来只存在于生成的 run.go 闭包里，业务代码拿不到
// 下载地址；而 services/* 又不允许 import app/boot（领域隔离红线），
// 结果就是「代理能跑，但业务没法告诉设备去哪儿下」。

// fileproxyProject 构造一个启用 [fileproxy] 的服务。
func fileproxyProject(t *testing.T) (*ir.Project, ir.Service) {
	t.Helper()
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	s.FileProxy = ir.FileProxySpec{
		Enabled:       true,
		Addr:          "0.0.0.0:8080",
		OSS:           "https://bucket.oss-cn-hangzhou.aliyuncs.com",
		CacheDir:      "/tools/repos",
		MaxSizeMB:     4096,
		MaxConcurrent: 8,
	}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	return p, s
}

// TestFileProxyStoreAccessor：store 必须暴露 FileProxy()，boot 必须注入。
func TestFileProxyStoreAccessor(t *testing.T) {
	p, _ := fileproxyProject(t)
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	fpFile := files["services/echo_server/infra/fileproxy.go"]
	if fpFile == "" {
		t.Fatal("缺少 infra/fileproxy.go")
	}
	assertParses(t, "fileproxy.go", fpFile)
	for _, want := range []string{
		"github.com/lucas-sw/prism/pkg/fileproxy",
		"func FileProxy() *fileproxy.Proxy",
		"func SetFileProxy(fp *fileproxy.Proxy)",
	} {
		if !strings.Contains(fpFile, want) {
			t.Fatalf("infra/fileproxy.go 缺少 %q\n%s", want, fpFile)
		}
	}

	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run := boot["internal/boot/echo_server/z_run.go"]
	if !strings.Contains(run, "infra.SetFileProxy(fp)") {
		t.Fatalf("run.go 必须把代理注入 infra：\n%s", run)
	}
	// 注入必须发生在 Start 成功之后，否则拿到的是 nil。
	if strings.Index(run, "fileproxy.Start") > strings.Index(run, "infra.SetFileProxy(fp)") {
		t.Fatal("SetFileProxy 必须在 fileproxy.Start 之后")
	}

	// 契约参数要如实落到装配里。
	for _, want := range []string{`MaxConcurrent:   8`, `MaxSizeMB:       4096`, `Addr:            "0.0.0.0:8080"`} {
		if !strings.Contains(run, want) {
			t.Fatalf("run.go 缺少契约参数 %q", want)
		}
	}
}

// TestStoreFilesOnlyWhenDeclared：工具没声明就不生成对应文件。
//
// 这与「一个工具一个单例文件」配套：不声明 [fileproxy] 的工程里
// 没有 infra/fileproxy.go，业务写 store.FileProxy() 会在编译期报错，
// 而不是运行期拿到 nil。
func TestStoreFilesOnlyWhenDeclared(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	for path := range files {
		if strings.Contains(path, "/infra/") {
			t.Fatalf("未声明任何工具时不应生成 store 文件：%s", path)
		}
	}

	// 未启用时 boot 不得启动代理，也不应 import store。
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run := boot["internal/boot/echo_server/z_run.go"]
	if strings.Contains(run, "fileproxy.Start") {
		t.Fatalf("未启用 [fileproxy] 时不应启动代理：\n%s", run)
	}
	if strings.Contains(run, "/store\"") {
		t.Fatalf("未声明工具时不应 import store：\n%s", run)
	}
}
