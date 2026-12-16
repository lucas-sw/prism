package emitter_test

import (
	"strings"
	"testing"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/emitter"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件锁定 [httpproxy] 的「用户可写」出口：
// 契约启用后，业务必须能从 store 拿到代理实例并拼下载地址。
//
// 回归背景：代理实例原来只存在于生成的 run.go 闭包里，业务代码拿不到
// 下载地址；而 services/* 又不允许 import app/boot（领域隔离红线），
// 结果就是「代理能跑，但业务没法告诉设备去哪儿下」。

// httpproxyProject 构造一个启用 [httpproxy] 的服务。
func httpproxyProject(t *testing.T) (*ir.Project, ir.Service) {
	t.Helper()
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	s.HTTPProxy = ir.HTTPProxySpec{
		Enabled:    true,
		ListenAddr: "0.0.0.0:8080",
		OSSOrigins: []string{"https://bucket.oss-cn-hangzhou.aliyuncs.com"},
		CacheDir:   "/tools/repos",
		MaxSizeMB:  4096,
	}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	return p, s
}

// TestHTTPProxyStoreAccessor：store 必须暴露 Proxy()，boot 必须注入。
func TestHTTPProxyStoreAccessor(t *testing.T) {
	p, _ := httpproxyProject(t)
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	fpFile := files["services/echo_server/httpproxy/httpproxy.go"]
	if fpFile == "" {
		t.Fatal("缺少 httpproxy/httpproxy.go")
	}
	assertParses(t, "httpproxy.go", fpFile)
	for _, want := range []string{
		"github.com/lucas-sw/prism/pkg/httpproxy",
		"func Proxy() *httpproxy.Proxy",
		"func Init(",
		"func SetObserver(",
		"func Observer()",
	} {
		if !strings.Contains(fpFile, want) {
			t.Fatalf("httpproxy/httpproxy.go 缺少 %q\n%s", want, fpFile)
		}
	}

	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run := boot["internal/boot/echo_server/z_run.go"]
	if !strings.Contains(run, "httpproxy.Init(fp, fp.BaseURL())") {
		t.Fatalf("run.go 必须把代理注入 httpproxy：\n%s", run)
	}
	// 注入必须发生在 Start 成功之后，否则拿到的是 nil。
	if strings.Index(run, "httpproxy.Start") > strings.Index(run, "httpproxy.Init(fp, fp.BaseURL())") {
		t.Fatal("httpproxy.Init 必须在 httpproxy.Start 之后")
	}

	// 契约参数要如实落到装配里。
	for _, want := range []string{`MaxSize:  4294967296`, `"0.0.0.0:8080"`, `httpproxy.Observer()`, `rt.OnClose(httpproxy.Close)`} {
		if !strings.Contains(run, want) {
			t.Fatalf("run.go 缺少契约参数 %q", want)
		}
	}
}

// TestStoreFilesOnlyWhenDeclared：工具没声明就不生成对应文件。
//
// 这与「一个工具一个单例文件」配套：不声明 [httpproxy] 的工程里
// 没有 httpproxy/httpproxy.go，业务写 httpproxy.Proxy() 会在编译期报错，
// 而不是运行期拿到 nil。
func TestStoreFilesOnlyWhenDeclared(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	for path := range files {
		if strings.Contains(path, "/infra/") || strings.Contains(path, "/cache/") || strings.Contains(path, "/httpproxy/") {
			t.Fatalf("未声明任何工具时不应生成 store 文件：%s", path)
		}
	}

	// 未启用时 boot 不得启动代理，也不应 import store。
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run := boot["internal/boot/echo_server/z_run.go"]
	if strings.Contains(run, "httpproxy.Start") {
		t.Fatalf("未启用 [httpproxy] 时不应启动代理：\n%s", run)
	}
	if strings.Contains(run, "/store\"") {
		t.Fatalf("未声明工具时不应 import store：\n%s", run)
	}
}

// TestOSSAddressEmission 验证两个地址按声明顺序生成，签名与普通模式使用同一切片。
func TestOSSAddressEmission(t *testing.T) {
	p, _ := httpproxyProject(t)
	fp := &p.Services[0].HTTPProxy
	fp.ListenAddr = "0.0.0.0:7001"
	fp.CADir = "/appops/dcps/ssl"
	fp.DownloadBaseURL = "http://172.168.18.1:7001"
	fp.OSSOrigins = []string{"c=https://three.example", "a=https://two.example"}
	for _, driver := range []string{"url", "oss"} {
		if driver == "oss" {
			fp.OSSAK, fp.OSSSK = "test", "test"
		}
		boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
		code := boot["internal/boot/echo_server/z_run.go"]
		assertParses(t, "z_run.go", code)
		if !strings.Contains(code, `CADir: "/appops/dcps/ssl"`) || !strings.Contains(code, `Start(fpCfg, "0.0.0.0:7001")`) || !strings.Contains(code, `DownloadBaseURL: "http://172.168.18.1:7001"`) {
			t.Fatalf("listen and download addresses must remain distinct:\n%s", code)
		}
		first, second := strings.Index(code, fp.OSSOrigins[0]), strings.Index(code, fp.OSSOrigins[1])
		if first < 0 || second <= first || !strings.Contains(code, "Addresses: []string{") || !strings.Contains(code, `"`+driver+`"`) {
			t.Fatalf("missing %s addresses in %s", driver, code)
		}
	}
}
