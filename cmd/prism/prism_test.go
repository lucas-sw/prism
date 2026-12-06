package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// writeProject 在临时目录构造一个最小工程。
func writeProject(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func readFileT(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// TestDiscoverSingle 验证单服务发现（apps/<svc>/proto）。
func TestDiscoverSingle(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n[cache]\nenabled=true\n",
		"apps/ceis/app.go":           "package ceis\n",
		"prism.toml":                 "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if proj.Module != "example.com/demo" {
		t.Fatalf("module = %q", proj.Module)
	}
	if len(proj.Protos) != 1 || proj.Protos[0].Name != "ceis" {
		t.Fatalf("protos = %+v", proj.Protos)
	}
	if proj.Protos[0].PkgName != "ceispb" {
		t.Fatalf("pkg = %q", proj.Protos[0].PkgName)
	}
	if len(proj.Services) != 1 || proj.Services[0].Role != "server" || !proj.Services[0].Cache {
		t.Fatalf("services = %+v", proj.Services)
	}
}

// TestDiscoverDerived 验证同协议派生实例。
func TestDiscoverDerived(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ogcp/proto/ogcp.proto": "x",
		"apps/ogcp/proto/ogcp.toml":  "[prism]\nroles=[\"client\"]\n[service]\nrole=\"client\"\n",
		"apps/ogcp/app.go":           "package ogcp\n",
		"apps/ogcp_backup/app.go":    "package ogcpbackup\n",
		"prism.toml": `[services.ogcp]
dial = "127.0.0.1:19200"

[services.ogcp_backup]
proto = "ogcp"
dial = "127.0.0.1:19201"
`,
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(proj.Services) != 2 {
		t.Fatalf("services = %+v", proj.Services)
	}
	if proj.Services[0].Name != "ogcp" || proj.Services[1].Name != "ogcp_backup" {
		t.Fatalf("顺序或名称不符: %+v", proj.Services)
	}
	if proj.Services[1].Proto != "ogcp" {
		t.Fatalf("派生服务应复用 ogcp: %+v", proj.Services[1])
	}
	if proj.Services[1].SvcVar() != "SvcOgcpBackup" {
		t.Fatalf("SvcVar = %q", proj.Services[1].SvcVar())
	}
}

// TestCheckIsolation 覆盖新隔离红线的正反例。
func TestCheckIsolation(t *testing.T) {
	base := map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/app.go":           "package ceis\n",
		"apps/ogcp/app.go":           "package ogcp\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ogcp/proto/ogcp.proto": "x",
		"internal/p/prism.go":        "package p\n",
		"internal/app/run.go":        "package app\n",
	}
	cases := []struct {
		name  string
		files map[string]string
		want  int
	}{
		{"干净工程", nil, 0},
		{"跨服引用 proto 允许", map[string]string{
			"apps/ceis/sub/x.go": "package sub\n\nimport _ \"example.com/demo/apps/ogcp/proto\"\n",
		}, 0},
		{"同服子包互引允许", map[string]string{
			"apps/ceis/state/s.go": "package state\n\nimport _ \"example.com/demo/apps/ceis\"\n",
		}, 0},
		{"跨服引用业务包拦截", map[string]string{
			"apps/ceis/x.go": "package ceis\n\nimport _ \"example.com/demo/apps/ogcp\"\n",
		}, 1},
		{"跨服子包引用业务子包拦截", map[string]string{
			"apps/ceis/sub/x.go": "package sub\n\nimport _ \"example.com/demo/apps/ogcp/state\"\n",
		}, 1},
		{"internal/p 引用业务包拦截", map[string]string{
			"internal/p/bad.go": "package p\n\nimport _ \"example.com/demo/apps/ceis\"\n",
		}, 1},
		{"internal/p 引用 internal/app 拦截", map[string]string{
			"internal/p/bad2.go": "package p\n\nimport _ \"example.com/demo/internal/app\"\n",
		}, 1},
		{"internal/p 引用 proto 允许", map[string]string{
			"internal/p/ok.go": "package p\n\nimport _ \"example.com/demo/apps/ceis/proto\"\n",
		}, 0},
		{"business imports internal/app 拦截", map[string]string{
			"apps/ceis/x.go": "package ceis\n\nimport _ \"example.com/demo/internal/app\"\n",
		}, 1},
		{"service subpackage imports internal/app 拦截", map[string]string{
			"apps/ceis/state/s.go": "package state\n\nimport _ \"example.com/demo/internal/app\"\n",
		}, 1},
		{"apps imports internal/p 允许", map[string]string{
			"apps/ceis/y.go": "package ceis\n\nimport _ \"example.com/demo/internal/p\"\n",
		}, 0},
		{"proto imports own business 拦截", map[string]string{
			"apps/ceis/proto/p.go": "package ceis\n\nimport _ \"example.com/demo/apps/ceis\"\n",
		}, 1},
		{"proto imports internal/p 拦截", map[string]string{
			"apps/ceis/proto/q.go": "package ceis\n\nimport _ \"example.com/demo/internal/p\"\n",
		}, 1},
		{"proto imports internal/app 拦截", map[string]string{
			"apps/ceis/proto/r.go": "package ceis\n\nimport _ \"example.com/demo/internal/app\"\n",
		}, 1},
		{"proto imports other proto 拦截", map[string]string{
			"apps/ceis/proto/s.go": "package ceis\n\nimport _ \"example.com/demo/apps/ogcp/proto\"\n",
		}, 1},
		{"proto imports prism runtime 允许", map[string]string{
			"apps/ceis/proto/t.go": "package ceis\n\nimport _ \"github.com/lucas-sw/prism/pkg/interaction\"\n",
		}, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range base {
				files[k] = v
			}
			for k, v := range c.files {
				files[k] = v
			}
			root := writeProject(t, files)
			v, err := checkIsolation(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(v) != c.want {
				t.Fatalf("violations = %v, want %d", v, c.want)
			}
		})
	}
}

// TestAssembleIdempotent 验证重复装配不覆盖用户文件、生成物稳定。
func TestAssembleIdempotent(t *testing.T) {
	root := writeProject(t, map[string]string{
		"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto": "x",
		"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
		"prism.toml":                 "[log]\nlevel = \"info\"\n",
	})
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := assemble(proj, false); err != nil {
		t.Fatal(err)
	}

	userFiles := []string{
		"main.go",
		filepath.Join("internal", "p", "api.go"),
		filepath.Join("apps", "ceis", "app.go"),
	}
	custom := "\n// 用户自定义\n"
	for _, f := range userFiles {
		path := filepath.Join(root, f)
		data := readFileT(t, path)
		if err := os.WriteFile(path, []byte(data+custom), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	genFiles := []string{
		filepath.Join("internal", "p", "prism.go"),
		filepath.Join("internal", "app", "run.go"),
	}
	before := map[string]string{}
	for _, f := range genFiles {
		before[f] = readFileT(t, filepath.Join(root, f))
	}

	proj2, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	if err := assemble(proj2, false); err != nil {
		t.Fatal(err)
	}

	for _, f := range userFiles {
		if got := readFileT(t, filepath.Join(root, f)); !strings.HasSuffix(got, custom) {
			t.Fatalf("%s 被覆盖", f)
		}
	}
	for _, f := range genFiles {
		if got := readFileT(t, filepath.Join(root, f)); got != before[f] {
			t.Fatalf("%s 生成不稳定\n--- before ---\n%s\n--- after ---\n%s", f, before[f], got)
		}
	}
}

// TestAPIInterfaceDetection 验证只有声明了 <Title>API 才生成 API 字段。
func TestAPIInterfaceDetection(t *testing.T) {
	files := map[string]string{
		"go.mod":                           "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/proto/ceis.proto":       "x",
		"apps/ceis/proto/ceis.toml":        "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
		"apps/monitor/proto/monitor.proto": "x",
		"apps/monitor/proto/monitor.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
		"internal/p/api.go": `package p

import "context"

type CeisAPI interface {
	Ping(ctx context.Context) error
}
`,
		"prism.toml": "[log]\nlevel = \"info\"\n",
	}
	root := writeProject(t, files)
	proj, err := Discover(root)
	if err != nil {
		t.Fatal(err)
	}
	apiSet, err := detectCrossServiceAPIs(proj)
	if err != nil {
		t.Fatal(err)
	}
	if !apiSet["ceis"] {
		t.Fatal("应识别 CeisAPI")
	}
	if apiSet["monitor"] {
		t.Fatal("未声明的服务不应生成 API")
	}
	if err := assemble(proj, false); err != nil {
		t.Fatal(err)
	}
	prismGo := readFileT(t, filepath.Join(root, "internal", "p", "prism.go"))
	if !strings.Contains(prismGo, "CeisAPI") {
		t.Fatal("CeisHandle 应包含 API 字段")
	}
	if strings.Contains(prismGo, "MonitorAPI") {
		t.Fatal("MonitorHandle 不应包含空壳 API 字段")
	}
}

// TestScaffoldInit 验证 init 产物。
func TestScaffoldInit(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo"); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"go.mod", "main.go", "prism.toml", "internal/p/api.go"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少 %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "apps")); err != nil {
		t.Fatal("缺少 apps/ 目录")
	}
	if _, err := os.Stat(filepath.Join(root, "internal/p/p.go")); err == nil {
		t.Fatal("不应再生成 p.go")
	}
	mainSrc := readFileT(t, filepath.Join(root, "main.go"))
	if !strings.Contains(mainSrc, "example.com/demo/internal/app") {
		t.Fatalf("main.go 未引用模块 app 包: %s", mainSrc)
	}
}

// TestScaffoldAdd 验证 add 产物（普通服务与派生服务）。
func TestScaffoldAdd(t *testing.T) {
	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/demo"); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, "127.0.0.1:19100", ""); err != nil {
		t.Fatal(err)
	}
	protoSrc := readFileT(t, filepath.Join(root, "apps", "ceis", "proto", "ceis.proto"))
	if !strings.Contains(protoSrc, `option go_package = "example.com/demo/apps/ceis/proto;ceispb"`) {
		t.Fatalf("go_package 不符: %s", protoSrc)
	}
	tomlSrc := readFileT(t, filepath.Join(root, "apps", "ceis", "proto", "ceis.toml"))
	if !strings.Contains(tomlSrc, "[cache]") {
		t.Fatalf("契约缺少 cache: %s", tomlSrc)
	}
	if _, err := os.Stat(filepath.Join(root, "apps", "ceis", "app.go")); err != nil {
		t.Fatal("缺少 app.go")
	}

	// 派生服务：不创建 proto/
	if err := scaffoldAdd(root, "ceis_backup", "server", false, "127.0.0.1:19101", "ceis"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "apps", "ceis_backup", "proto")); err == nil {
		t.Fatal("派生服务不应创建 proto/")
	}
	tomlAll := readFileT(t, filepath.Join(root, "prism.toml"))
	if !strings.Contains(tomlAll, "[services.ceis_backup]") || !strings.Contains(tomlAll, `proto = "ceis"`) {
		t.Fatalf("prism.toml 缺少派生配置: %s", tomlAll)
	}

	// 重复 add 不覆盖
	protoPath := filepath.Join(root, "apps", "ceis", "proto", "ceis.proto")
	if err := os.WriteFile(protoPath, []byte("custom"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, "", ""); err != nil {
		t.Fatal(err)
	}
	if got := readFileT(t, protoPath); got != "custom" {
		t.Fatal("重复 add 覆盖了用户协议")
	}
}

// TestGenEndToEnd 端到端生成（需 protoc，缺失自动跳过）。
func TestGenEndToEnd(t *testing.T) {
	if _, err := exec.LookPath("protoc"); err != nil {
		t.Skip("protoc 不可用，跳过端到端")
	}
	repoRoot, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	binDir := t.TempDir()
	plugin := filepath.Join(binDir, "protoc-gen-prism")
	build := exec.Command("go", "build", "-o", plugin, "./cmd/protoc-gen-prism")
	build.Dir = repoRoot
	if out, err := build.CombinedOutput(); err != nil {
		t.Skipf("构建 protoc-gen-prism 失败: %v\n%s", err, out)
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	root := t.TempDir()
	if err := scaffoldInit(root, "example.com/e2e"); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ceis", "server", true, "127.0.0.1:19100", ""); err != nil {
		t.Fatal(err)
	}
	if err := scaffoldAdd(root, "ogcp", "client", false, "127.0.0.1:19200", ""); err != nil {
		t.Fatal(err)
	}
	gomod := filepath.Join(root, "go.mod")
	if err := os.WriteFile(gomod, []byte(readFileT(t, gomod)+"\nreplace github.com/lucas-sw/prism => "+repoRoot+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := generate(root, false); err != nil {
		t.Fatalf("gen: %v", err)
	}
	for _, f := range []string{
		"apps/ceis/proto/ceis.pb.go",
		"apps/ceis/proto/ceis_prism.go",
		"internal/p/prism.go",
		"internal/app/run.go",
		"apps/ceis/app.go",
		"main.go",
	} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Fatalf("缺少生成文件 %s", f)
		}
	}
	prismGo := readFileT(t, filepath.Join(root, "internal", "p", "prism.go"))
	if !strings.Contains(prismGo, "Cache *cache.Cache") {
		t.Fatal("开启 cache 的服务未暴露 Cache 句柄")
	}
	if strings.Contains(prismGo, "CeisAPI") {
		t.Fatal("未声明 CeisAPI 时不应生成 API 字段")
	}

	// 声明跨服接口后重新生成，应出现 API 字段并参与装配
	apiPath := filepath.Join(root, "internal", "p", "api.go")
	if err := os.WriteFile(apiPath, []byte(`package p

import "context"

type CeisAPI interface {
	LastStatus(ctx context.Context) error
}

func initUser() error { return nil }
func closeUser() error { return nil }
`), 0o644); err != nil {
		t.Fatal(err)
	}
	// 服务侧实现该接口（由 Go 编译器强校验）
	appPath := filepath.Join(root, "apps", "ceis", "app.go")
	impl := readFileT(t, appPath) + `
// LastStatus 实现 p.CeisAPI。
func (s *Service) LastStatus(ctx context.Context) error { return nil }
`
	if err := os.WriteFile(appPath, []byte(impl), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := generate(root, false); err != nil {
		t.Fatalf("二次 gen: %v", err)
	}
	prismGo = readFileT(t, filepath.Join(root, "internal", "p", "prism.go"))
	if !strings.Contains(prismGo, "CeisAPI") {
		t.Fatalf("声明后应生成 API 字段:\n%s", prismGo)
	}

	buildAll := exec.Command("go", "build", "./...")
	buildAll.Dir = root
	buildAll.Env = append(os.Environ(), "GOFLAGS=-mod=mod")
	if out, err := buildAll.CombinedOutput(); err != nil {
		t.Fatalf("生成工程编译失败: %v\n%s", err, out)
	}
	if v, err := checkIsolation(root); err != nil || len(v) != 0 {
		t.Fatalf("隔离检查失败: %v %v", v, err)
	}
}

// TestGeneratedLoggerPriority 验证注入的 logger 优先于 prism.toml。
func TestGeneratedLoggerPriority(t *testing.T) {
	proj := &Project{Module: "example.com/demo", Services: []Service{
		{Name: "ceis", Proto: "ceis", Role: "server"},
	}, Protos: []Proto{{Name: "ceis", PkgName: "ceispb"}}}
	out := renderAppRun(proj, nil)
	if !strings.Contains(out, "logger := o.logger") {
		t.Fatal("应保留显式注入的 logger")
	}
	if strings.Contains(out, "if cfg.Log.Level != \"\" {\n\t\tlogger = assembly.NewLogger") {
		t.Fatal("注入 logger 不应被配置覆盖")
	}
	if !strings.Contains(out, "if logger == nil {") {
		t.Fatal("未注入时才应按配置构造 logger")
	}
}

// TestPHookDetection 验证 internal/p 可选生命周期钩子的 AST 感知。
func TestPHookDetection(t *testing.T) {
	base := func(apiGo string) *Project {
		root := writeProject(t, map[string]string{
			"go.mod":                     "module example.com/demo\n\ngo 1.21\n",
			"apps/ceis/proto/ceis.proto": "x",
			"apps/ceis/proto/ceis.toml":  "[prism]\nroles=[\"server\"]\n[service]\nrole=\"server\"\n",
			"internal/p/api.go":          apiGo,
			"prism.toml":                 "[log]\nlevel = \"info\"\n",
		})
		proj, err := Discover(root)
		if err != nil {
			t.Fatal(err)
		}
		return proj
	}

	none := base("package p\n")
	hooks, err := detectPHooks(none)
	if err != nil {
		t.Fatal(err)
	}
	if hooks.Init != "" || hooks.Close != "" {
		t.Fatalf("无钩子时不应生成调用: %+v", hooks)
	}
	src := renderPrismGo(none, nil, hooks)
	if strings.Contains(src, "initUser") || strings.Contains(src, "closeUser") {
		t.Fatal("无钩子时不应引用 initUser/closeUser")
	}
	if !strings.Contains(src, "initMu") {
		t.Fatal("应使用 initMu 保护初始化状态")
	}
	if strings.Contains(src, "sync.Once") {
		t.Fatal("不应再使用 sync.Once")
	}

	funcs := base("package p\n\nfunc initUser() error { return nil }\n\nfunc closeUser() error { return nil }\n")
	hooks, _ = detectPHooks(funcs)
	if hooks.Init != "func" || hooks.Close != "func" {
		t.Fatalf("函数钩子识别失败: %+v", hooks)
	}
	src = renderPrismGo(funcs, nil, hooks)
	if !strings.Contains(src, "initUser()") || !strings.Contains(src, "closeUser()") {
		t.Fatal("应生成函数钩子调用")
	}

	vars := base("package p\n\nvar OnInit func() error\n\nvar OnClose func() error\n")
	hooks, _ = detectPHooks(vars)
	if hooks.Init != "var" || hooks.Close != "var" {
		t.Fatalf("变量钩子识别失败: %+v", hooks)
	}
	src = renderPrismGo(vars, nil, hooks)
	if !strings.Contains(src, "OnInit()") || !strings.Contains(src, "OnClose()") {
		t.Fatal("应生成变量钩子调用")
	}
}

// TestGeneratedAppOmitsFraming 验证生成代码不写死 framing。
func TestGeneratedAppOmitsFraming(t *testing.T) {
	proj := &Project{Module: "example.com/demo", Services: []Service{
		{Name: "ceis", Proto: "ceis", Role: "server"},
	}, Protos: []Proto{{Name: "ceis", PkgName: "ceispb"}}}
	src := renderAppRun(proj, nil)
	if strings.Contains(src, `Framing: "cmd16"`) {
		t.Fatal("生成代码不应硬编码 framing")
	}
	if !strings.Contains(src, "apps/") {
		t.Fatal("注释应指向 apps/* 目录")
	}
}
