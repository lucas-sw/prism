package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeInitFixture 构造一个含 configs 的工程目录。
func writeInitFixture(t *testing.T, groups ...string) string {
	t.Helper()
	root := t.TempDir()

	for i, g := range groups {
		dir := filepath.Join(root, "configs", g)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		proto := "syntax = \"proto3\";\npackage " + g + ";\n" +
			"option go_package = \"example.com/x/protocol/" + g + ";" + g + "pb\";\n" +
			"message LoginReq { string client_id = 1; }\n" +
			"message LoginAns { bool ok = 1; }\n"
		if err := os.WriteFile(filepath.Join(dir, g+".proto"), []byte(proto), 0o644); err != nil {
			t.Fatal(err)
		}
		toml := "port = " + itoa(19600+i) + "\n\n" +
			"[[command]]\ngroup = \"" + g + "\"\ninitiator = \"client\"\n" +
			"req_cmd = 0x01\nreq_msg = \"LoginReq\"\n" +
			"resp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
		if err := os.WriteFile(filepath.Join(dir, g+".server.toml"), []byte(toml), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

// runInitCaptured 执行 init 并返回终端输出。
func runInitCaptured(t *testing.T, opt initOptions) (string, error) {
	t.Helper()
	var buf bytes.Buffer
	opt.Out = &buf
	err := runInit(opt)
	return buf.String(), err
}

// TestRunInitFromConfigs 验证从已有 configs 生成工程骨架。
func TestRunInitFromConfigs(t *testing.T) {
	root := writeInitFixture(t, "device")

	if _, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/demo", ModuleSet: true}); err != nil {
		t.Fatalf("不应报错: %v", err)
	}

	// prism.toml 由 prism gen 按需创建，init 不再生成空骨架。
	for _, f := range []string{"go.mod", "main.go"} {
		if _, err := os.Stat(filepath.Join(root, f)); err != nil {
			t.Errorf("缺少 %s", f)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "prism.toml")); err == nil {
		t.Error("init 不应生成 prism.toml（由 gen 按需创建）")
	}
	data, err := os.ReadFile(filepath.Join(root, "go.mod"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "module example.com/demo") {
		t.Errorf("go.mod 模块路径不符: %s", string(data))
	}
}

// TestRunInitNoConfigs 验证「目录有内容但没有 configs」时报错且给出 Hint。
//
// 空目录不再报错（那是新工程），见 TestInitInCurrentDir。
func TestRunInitNoConfigs(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/x", ModuleSet: true})
	if err == nil {
		t.Fatal("非空目录且无 configs 应报错")
	}
	assertFormat(t, err, "[init:contracts]", "prism init")
}

// TestRunInitMissingProto 验证 proto 缺失时报错，且不残留 go.mod。
func TestRunInitMissingProto(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "configs", "dev")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	toml := "port = 19600\n\n[[command]]\ngroup = \"dev\"\ninitiator = \"client\"\n" +
		"req_cmd = 0x01\nreq_msg = \"LoginReq\"\nresp_cmd = 0x81\nresp_msg = \"LoginAns\"\nbind_field = \"client_id\"\n"
	if err := os.WriteFile(filepath.Join(dir, "dev.server.toml"), []byte(toml), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/x", ModuleSet: true})
	if err == nil {
		t.Fatal("proto 缺失应报错")
	}
	// 校验必须在写文件之前完成
	if _, err := os.Stat(filepath.Join(root, "go.mod")); err == nil {
		t.Error("失败后不应残留 go.mod")
	}
}

// TestRunInitSingleTOML 验证 -toml 只解析指定文件，忽略其他坏文件。
func TestRunInitSingleTOML(t *testing.T) {
	root := writeInitFixture(t, "a", "b")
	// 把 b 的 toml 写坏
	bad := filepath.Join(root, "configs", "b", "b.server.toml")
	if err := os.WriteFile(bad, []byte("this is not toml <<<"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := runInitCaptured(t, initOptions{
		Root:      root,
		Module:    "example.com/x",
		ModuleSet: true,
		TOML:      filepath.Join("configs", "a", "a.server.toml"),
	})
	if err != nil {
		t.Fatalf("指定单个 toml 时不应受其他文件影响: %v", err)
	}
}

// TestRunInitModuleFromDir 验证未给 module 时取目录基名。
func TestRunInitModuleFromDir(t *testing.T) {
	root := writeInitFixture(t, "dev")
	if _, err := runInitCaptured(t, initOptions{Root: root}); err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	data, _ := os.ReadFile(filepath.Join(root, "go.mod"))
	want := "module " + filepath.Base(root)
	if !strings.Contains(string(data), want) {
		t.Errorf("应使用目录名作为模块路径，期望含 %q，得到 %s", want, string(data))
	}
}

// chdirTemp 切换到临时目录并在测试结束后切回。
func chdirTemp(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	old, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(old) })
	return dir
}

// TestInitSubdirCreatesProject 验证 `prism init opss` 在子目录建工程，且不污染当前目录。
func TestInitSubdirCreatesProject(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	if code := cmdInit([]string{"opss"}); code != 0 {
		t.Fatalf("init opss 退出码 %d", code)
	}

	for _, f := range []string{"go.mod", "main.go", "internal/common/consts.go"} {
		if _, err := os.Stat(filepath.Join(cwd, "opss", f)); err != nil {
			t.Errorf("opss/ 下缺少 %s", f)
		}
	}
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "opss" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("当前目录应只有 opss/，实际: %v", names)
	}

	gomod := readFileT(t, filepath.Join(cwd, "opss", "go.mod"))
	if !strings.Contains(gomod, "module opss\n") {
		t.Errorf("未指定 -m 时应取目录基名 opss:\n%s", gomod)
	}
}

// TestInitSubdirWithModule 验证目录与 module 分别生效。
func TestInitSubdirWithModule(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	// flag 放在位置参数之后，验证参数顺序不影响解析。
	if code := cmdInit([]string{"opss", "-m", "example.com/opss"}); code != 0 {
		t.Fatalf("init opss -m example.com/opss 退出码 %d", code)
	}
	gomod := readFileT(t, filepath.Join(cwd, "opss", "go.mod"))
	if !strings.Contains(gomod, "module example.com/opss\n") {
		t.Errorf("module 应为 example.com/opss:\n%s", gomod)
	}
	if _, err := os.Stat(filepath.Join(cwd, "go.mod")); err == nil {
		t.Fatal("当前目录不应被写入 go.mod")
	}
}

// TestInitInCurrentDir 验证 `prism init`（不传 dir）在当前目录初始化。
func TestInitInCurrentDir(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	if code := cmdInit(nil); code != 0 {
		t.Fatalf("init 退出码 %d", code)
	}
	for _, f := range []string{"go.mod", "main.go", "internal/common/utils.go", "configs"} {
		if _, err := os.Stat(filepath.Join(cwd, f)); err != nil {
			t.Errorf("当前目录缺少 %s", f)
		}
	}
}

// TestInitInGitRepo 验证只有 .git/.gitignore 的目录仍按「空目录」初始化。
func TestInitInGitRepo(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)
	if err := os.MkdirAll(filepath.Join(cwd, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(cwd, ".gitignore"), []byte(".bin/\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if code := cmdInit(nil); code != 0 {
		t.Fatalf("git init 后的目录应可直接初始化，退出码 %d", code)
	}
	if _, err := os.Stat(filepath.Join(cwd, "go.mod")); err != nil {
		t.Fatalf("缺少 go.mod: %v", err)
	}
}

// TestInitRejectsModulePathAsDir 验证 `prism init github.com/acme/opss` 被拦截。
func TestInitRejectsModulePathAsDir(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	for _, arg := range []string{"github.com/acme/opss", "example.com/opss", "gitlab.internal.corp/dcpc/prism"} {
		_, err := runInitCaptured(t, initOptions{Root: arg})
		if err == nil {
			t.Fatalf("%q 应被拦截", arg)
		}
		assertFormat(t, err, "[init:arg]", "prism init <目录名> -m <module>")
	}
	// 拦截时不得创建任何目录
	entries, err := os.ReadDir(cwd)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("被拦截后不应创建目录，实际: %v", names)
	}
}

// TestInitRepeatReportsSkipped 验证重复执行如实报告「已存在（跳过）」，
// 不出现「未覆盖任何已有文件」却又声称「已创建」的自相矛盾。
func TestInitRepeatReportsSkipped(t *testing.T) {
	isolateConfig(t)
	chdirTemp(t)

	if code := cmdInit([]string{"app", "-m", "example.com/app"}); code != 0 {
		t.Fatalf("首次 init 退出码 %d", code)
	}
	out, err := runInitCaptured(t, initOptions{Root: "app"})
	if err != nil {
		t.Fatalf("重复 init 不应报错: %v", err)
	}

	if strings.Contains(out, "新创建") {
		t.Errorf("重复执行不应再声称「新创建」:\n%s", out)
	}
	if !strings.Contains(out, "已存在（跳过）") {
		t.Errorf("重复执行应报告「已存在（跳过）」:\n%s", out)
	}
	if !strings.Contains(out, "工程已存在（未覆盖任何已有文件）") {
		t.Errorf("标题应说明未覆盖:\n%s", out)
	}

	// 第一次的输出应当相反：有新创建、无跳过。
	first, err := runInitCaptured(t, initOptions{Root: "fresh", Module: "example.com/fresh", ModuleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(first, "新创建") || strings.Contains(first, "已存在（跳过）") {
		t.Errorf("首次执行应只报告新创建:\n%s", first)
	}
}

// TestInitOutputShowsPathsAndModule 验证输出顶部有绝对目录、模块与契约相对路径。
func TestInitOutputShowsPathsAndModule(t *testing.T) {
	isolateConfig(t)
	root := writeInitFixture(t, "dcps")

	out, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/dcps", ModuleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(root)
	for _, want := range []string{
		"目录    " + abs,
		"模块    example.com/dcps",
		"新创建（",
		"configs/dcps/dcps.server.toml",
		"proto=configs/dcps/dcps.proto",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("输出缺少 %q:\n%s", want, out)
		}
	}
	// 契约不能只打印裸文件名。
	if strings.Contains(out, " dcps.server.toml ") {
		t.Errorf("契约应打印相对工程根的路径:\n%s", out)
	}
}

// TestInitNextStepsCd 验证 dir 不是当前目录时，下一步先 cd。
func TestInitNextStepsCd(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	out, err := runInitCaptured(t, initOptions{Root: "opss"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "1) cd opss") {
		t.Errorf("dir 非当前目录时应先提示 cd:\n%s", out)
	}

	_ = cwd
}

// TestInitCurrentDirNextSteps 验证在当前目录初始化时「下一步」不含 cd。
func TestInitCurrentDirNextSteps(t *testing.T) {
	isolateConfig(t)
	chdirTemp(t)

	out, err := runInitCaptured(t, initOptions{Root: "."})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "cd ") {
		t.Errorf("在当前目录初始化不应提示 cd:\n%s", out)
	}
}

// TestInitNextStepsWithLocalReplace 验证本地 replace 已写入时不再提示 go get。
func TestInitNextStepsWithLocalReplace(t *testing.T) {
	isolateConfig(t)
	prismSrc := t.TempDir()
	if err := os.WriteFile(filepath.Join(prismSrc, "go.mod"), []byte("module github.com/lucas-sw/prism\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := saveProxy(prismSrc); err != nil {
		t.Fatal(err)
	}

	root := writeInitFixture(t, "dev")
	out, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/x", ModuleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "go get github.com/lucas-sw/prism") {
		t.Errorf("已写入本地 replace 时不应再提示 go get:\n%s", out)
	}
	if !strings.Contains(out, "replace") {
		t.Errorf("应说明 replace 已写入:\n%s", out)
	}
	gomod := readFileT(t, filepath.Join(root, "go.mod"))
	if !strings.Contains(gomod, "replace github.com/lucas-sw/prism => "+prismSrc) {
		t.Errorf("go.mod 缺少 replace:\n%s", gomod)
	}
}

// TestInitGoGetUsesLatestNotStaleVersion 验证未配置 replace 时提示的版本不写死过期版本。
func TestInitGoGetUsesLatestNotStaleVersion(t *testing.T) {
	isolateConfig(t)
	root := writeInitFixture(t, "dev")
	out, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/x", ModuleSet: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out, "v0.0.3") || strings.Contains(out, "v0.1.1") {
		t.Errorf("不应写死历史版本:\n%s", out)
	}
	if !strings.Contains(out, "go get github.com/lucas-sw/prism@latest") {
		t.Errorf("应提示获取最新版本:\n%s", out)
	}
}

// TestParseInitArgs 覆盖参数解析：顺序无关、缺值报错、位置参数上限。
func TestParseInitArgs(t *testing.T) {
	cases := []struct {
		name      string
		args      []string
		wantDir   string
		wantMod   string
		wantErr   bool
		moduleSet bool
	}{
		{name: "空参数", args: nil, wantDir: "."},
		{name: "仅目录", args: []string{"opss"}, wantDir: "opss"},
		{name: "目录后跟 -m", args: []string{"opss", "-m", "example.com/opss"}, wantDir: "opss", wantMod: "example.com/opss", moduleSet: true},
		{name: "-m 在前", args: []string{"-m", "example.com/opss", "opss"}, wantDir: "opss", wantMod: "example.com/opss", moduleSet: true},
		{name: "长选项等号", args: []string{"opss", "--module=example.com/opss"}, wantDir: "opss", wantMod: "example.com/opss", moduleSet: true},
		{name: "两点目录", args: []string{"../svc"}, wantDir: "../svc"},
		{name: "缺值", args: []string{"opss", "-m"}, wantErr: true},
		{name: "未知参数", args: []string{"-x"}, wantErr: true},
		{name: "两个目录", args: []string{"a", "b"}, wantErr: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := parseInitArgs(tc.args)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("应报错，得到 %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("不应报错: %v", err)
			}
			if got.dir != tc.wantDir || got.module != tc.wantMod || got.moduleSet != tc.moduleSet {
				t.Fatalf("得到 %+v，期望 dir=%q module=%q set=%v", got, tc.wantDir, tc.wantMod, tc.moduleSet)
			}
		})
	}
}

// TestModulePathLike 覆盖「像模块路径」的判定，避免误伤普通目录名。
func TestModulePathLike(t *testing.T) {
	yes := []string{"github.com/acme/opss", "example.com/opss", "gitlab.internal.corp/dcpc/prism", "a.io/x"}
	no := []string{"opss", "my-project", ".", "..", "./services/opss", "services/opss", "v1.2.3", "a.b"}
	for _, s := range yes {
		if !modulePathLike(s) {
			t.Errorf("%q 应判定为模块路径", s)
		}
	}
	for _, s := range no {
		if modulePathLike(s) {
			t.Errorf("%q 不应判定为模块路径", s)
		}
	}
}

// TestRunInitEmptyConfigs 验证 configs/ 存在但为空时只补骨架（重复 init 的常态）。
func TestRunInitEmptyConfigs(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "configs"), 0o755); err != nil {
		t.Fatal(err)
	}
	out, err := runInitCaptured(t, initOptions{Root: root, Module: "example.com/x", ModuleSet: true})
	if err != nil {
		t.Fatalf("空 configs 不应阻塞 init: %v", err)
	}
	if !strings.Contains(out, "新创建") {
		t.Errorf("应生成骨架:\n%s", out)
	}
}

// assertFormat 校验错误统一格式：[prism/<layer>:<reason>] ... -> Hint: ...
func assertFormat(t *testing.T, err error, prefix, contains string) {
	t.Helper()
	msg := err.Error()
	if !strings.HasPrefix(msg, prefix) {
		t.Errorf("错误应以 %q 开头，得到 %q", prefix, msg)
	}
	if contains != "" && !strings.Contains(msg, contains) {
		t.Errorf("错误应包含 %q，得到 %q", contains, msg)
	}
	if !strings.Contains(msg, "-> Hint:") {
		t.Errorf("错误应包含 Hint，得到 %q", msg)
	}
}

// TestValidModulePath 覆盖模块路径校验：大小写都合法，路径形态错误被拦截。
func TestValidModulePath(t *testing.T) {
	ok := []string{
		"opss",
		"example.com/opss",
		"thousands-of-thunderbirds.com/DCPC/opss",
		"github.com/Acme/MyApp",
		"example.com/v2/app",
	}
	for _, m := range ok {
		if err := validModulePath(m); err != nil {
			t.Errorf("%q 应合法，得到 %v", m, err)
		}
	}

	bad := []string{
		"",
		"bad name",
		"example.com/中文",
		"/leading",
		"../up",
		"a//b",
		"a/",
		"a/../b",
	}
	for _, m := range bad {
		if err := validModulePath(m); err == nil {
			t.Errorf("%q 应被拒绝", m)
		}
	}
}

// TestInitAcceptsUppercaseModule 验证大写 module 路径在 init 中能真正落盘。
func TestInitAcceptsUppercaseModule(t *testing.T) {
	isolateConfig(t)
	cwd := chdirTemp(t)

	const mod = "thousands-of-thunderbirds.com/DCPC/opss"
	if code := cmdInit([]string{"opss", "-m", mod}); code != 0 {
		t.Fatalf("init 退出码 %d", code)
	}
	gomod := readFileT(t, filepath.Join(cwd, "opss", "go.mod"))
	if !strings.Contains(gomod, "module "+mod+"\n") {
		t.Fatalf("go.mod 未写入大写 module:\n%s", gomod)
	}
	mainSrc := readFileT(t, filepath.Join(cwd, "opss", "main.go"))
	if !strings.Contains(mainSrc, mod+"/internal/gen/app") {
		t.Fatalf("main.go 未引用大写 module:\n%s", mainSrc)
	}
}
