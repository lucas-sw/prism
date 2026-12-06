package main

import (
	"errors"
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// scaffoldInit 生成最小工程骨架：go.mod / main.go / prism.toml / apps/ / internal/p/api.go。
func scaffoldInit(root, module string) error {
	if module == "" {
		return fmt.Errorf("module 不能为空")
	}
	if err := writeIfAbsent(filepath.Join(root, "go.mod"), goModTemplate(module)); err != nil {
		return err
	}
	if err := writeIfAbsent(filepath.Join(root, "main.go"), renderMain(module)); err != nil {
		return err
	}
	if err := writeIfAbsent(filepath.Join(root, "prism.toml"), initialPrismTOML); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "apps"), 0o755); err != nil {
		return err
	}
	if err := writeIfAbsent(filepath.Join(root, "internal", "p", "api.go"), renderAPIOverview()); err != nil {
		return err
	}
	fmt.Printf("✓ 已初始化工程 %s\n", module)
	fmt.Println("  下一步: prism add <service> --role=server")
	return nil
}

// goModTemplate 生成初始 go.mod。
func goModTemplate(module string) string {
	return fmt.Sprintf(`module %s

go 1.21

require (
	github.com/BurntSushi/toml v1.5.0
	github.com/lucas-sw/prism v0.1.0
	google.golang.org/protobuf v1.31.0
)
`, module)
}

// scaffoldAdd 创建服务目录。
//
// 普通服务：apps/<name>/proto/<name>.proto + <name>.toml + apps/<name>/app.go
// 派生服务：只创建 apps/<name>/app.go，复用 --proto 指定服务的协议。
func scaffoldAdd(root, name, role string, cache bool, addr, baseProto string) error {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("服务名 %q 非法", name)
	}
	module, err := readModule(root)
	if err != nil {
		return err
	}
	appDir := filepath.Join(root, "apps", name)
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		return err
	}

	protoOwner := name
	if baseProto != "" {
		protoOwner = baseProto
		baseDir := filepath.Join(root, "apps", baseProto, "proto")
		if _, err := os.Stat(baseDir); err != nil {
			return fmt.Errorf("派生服务需要先存在协议目录 apps/%s/proto", baseProto)
		}
	} else {
		protoDir := filepath.Join(appDir, "proto")
		if err := os.MkdirAll(protoDir, 0o755); err != nil {
			return err
		}
		if err := writeIfAbsent(filepath.Join(protoDir, name+".proto"), renderProtoTemplate(module, name)); err != nil {
			return err
		}
		if err := writeIfAbsent(filepath.Join(protoDir, name+".toml"), renderServiceTOML(module, name, role, cache, addr)); err != nil {
			return err
		}
	}

	// app.go 依赖协议已存在，重新 Discover 后渲染
	proj, err := Discover(root)
	if err != nil {
		return err
	}
	if baseProto != "" {
		if err := registerDerivedService(root, proj, name, baseProto, role, addr); err != nil {
			return err
		}
		proj, err = Discover(root)
		if err != nil {
			return err
		}
	}
	svc, ok := findService(proj, name)
	if !ok {
		return fmt.Errorf("服务 %s 未被识别（检查 apps/%s/proto 是否存在）", name, protoOwner)
	}
	if err := writeIfAbsent(filepath.Join(appDir, "app.go"), renderAppGo(proj, svc)); err != nil {
		return err
	}

	fmt.Printf("✓ 已创建服务 apps/%s/\n", name)
	if baseProto != "" {
		fmt.Printf("  复用协议 apps/%s/proto\n", baseProto)
	}
	fmt.Println("  下一步: 编辑协议与棱镜契约，然后执行 prism gen")
	return nil
}

// findService 按名称查找服务。
func findService(proj *Project, name string) (Service, bool) {
	for _, s := range proj.Services {
		if s.Name == name {
			return s, true
		}
	}
	return Service{}, false
}

// registerDerivedService 把派生服务写入 prism.toml 的 [services.<alias>]。
func registerDerivedService(root string, proj *Project, name, base string, role string, addr string) error {
	path := filepath.Join(root, "prism.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	content := string(data)
	if hasTOMLSection(content, "services."+name) {
		return nil
	}
	if addr == "" {
		if role == "client" {
			addr = "127.0.0.1:19200"
		} else {
			addr = "127.0.0.1:19100"
		}
	}
	var b strings.Builder
	b.WriteString("\n[services." + name + "]\n")
	b.WriteString("proto = \"" + base + "\"\n")
	if role == "server" {
		b.WriteString("listen = \"" + addr + "\"\n")
	} else {
		b.WriteString("dial = \"" + addr + "\"\n")
		b.WriteString("client_id = \"" + name + "-001\"\n")
		b.WriteString("reconnect = \"1s\"\n")
	}
	b.WriteString("timeout = 5\n")
	return writeFile(path, content+b.String())
}

// renderProtoTemplate 生成最小可用协议：登录 + 周期心跳。
func renderProtoTemplate(module, name string) string {
	pkg := strings.ToLower(name)
	return fmt.Sprintf(`// %s 协议定义。修改后执行 prism gen。
syntax = "proto3";

package %s;

option go_package = "%s/apps/%s/proto;%spb";

message LoginReq { string client_id = 1; }
message LoginAns {
  bool ok = 1;
  uint32 heartbeat_s = 2;
}

message HeartbeatReq { string client_id = 1; }
message HeartbeatAns { uint64 server_time_ms = 1; }
`, name, pkg, module, name, pkg)
}

// renderServiceTOML 生成编译期契约（role / routes / cache）。
func renderServiceTOML(module, name, role string, cache bool, addr string) string {
	_ = module
	pkg := strings.ToLower(name)
	if addr == "" {
		addr = "127.0.0.1:19000"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# %s 服务契约：role + 路由 + 可选缓存\n", name)
	b.WriteString("[prism]\n")
	fmt.Fprintf(&b, "roles   = [%q]\n", role)
	b.WriteString("framing = \"cmd16\"\n")
	fmt.Fprintf(&b, "name    = %q\n\n", pkg)

	b.WriteString("[service]\n")
	fmt.Fprintf(&b, "name = %q\n", name)
	fmt.Fprintf(&b, "role = %q\n", role)
	fmt.Fprintf(&b, "addr = %q\n", addr)
	if role == "client" {
		fmt.Fprintf(&b, "client_id = %q\nreconnect = \"1s\"\n", name+"-001")
	}
	b.WriteString("\n[protocol]\nframing = \"cmd16\"\ntimeout = 5\n")
	b.WriteString("\n[log]\nlevel = \"info\"\n")
	if cache {
		b.WriteString("\n[cache]\nenabled = true\ndefault_ttl = \"10m\"\nmax_entries = 10000\n")
	}
	b.WriteString(`
# 登录：client_id 绑定为连接身份
[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "LoginReq"
resp_cmd   = 0x81
resp_msg   = "LoginAns"
bind_field = "client_id"

# 心跳：每 5 秒
[[command]]
group     = "session"
initiator = "client"
req_cmd   = 0x02
req_msg   = "HeartbeatReq"
resp_cmd  = 0x82
resp_msg  = "HeartbeatAns"
periodic  = "5s"
`)
	return b.String()
}

// initialPrismTOML 是工程级运行期配置模板。
const initialPrismTOML = `# 运行期配置：日志与各服务地址。服务条目由 prism gen 维护，可按需修改。

[log]
level = "info"

# 每个服务一节；派生实例用 proto = "<base>" 复用协议
# [services.ceis]
# listen = "127.0.0.1:19100"
# timeout = 5
# cache = "10m"
`

// writeIfAbsent 仅在文件不存在时写入，绝不覆盖用户内容。
func writeIfAbsent(path, content string) error {
	if _, err := os.Stat(path); err == nil {
		fmt.Printf("  跳过已存在文件 %s\n", path)
		return nil
	}
	return writeFile(path, content)
}

// writeFile 写文件并确保父目录存在。
func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

// writeGenerated 覆盖写生成物；Go 源码统一 gofmt 后再落盘。
func writeGenerated(path, content string) error {
	if strings.HasSuffix(path, ".go") {
		formatted, err := format.Source([]byte(content))
		if err != nil {
			return fmt.Errorf("gofmt %s: %w", path, err)
		}
		content = string(formatted)
	}
	return writeFile(path, content)
}

// hasTOMLSection 判断文件中是否存在未被注释的 [section]。
func hasTOMLSection(content, section string) bool {
	want := "[" + section + "]"
	for _, line := range strings.Split(content, "\n") {
		if strings.TrimSpace(line) == want {
			return true
		}
	}
	return false
}

// ensurePrismTOML 为缺失的服务补上运行期配置条目，不覆盖已有值。
func ensurePrismTOML(proj *Project) error {
	path := filepath.Join(proj.Root, "prism.toml")
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	existing := string(data)
	changed := false
	for _, s := range sortedServices(proj) {
		if hasTOMLSection(existing, "services."+s.Name) {
			continue
		}
		var b strings.Builder
		b.WriteString("\n[services." + s.Name + "]\n")
		if s.Role == "server" {
			b.WriteString("listen = \"127.0.0.1:19000\"\n")
		} else {
			b.WriteString("dial = \"127.0.0.1:19000\"\n")
			b.WriteString("client_id = \"" + s.Name + "-001\"\n")
			b.WriteString("reconnect = \"1s\"\n")
		}
		b.WriteString("timeout = 5\n")
		if s.Cache {
			b.WriteString("cache = \"10m\"\n")
		}
		existing += b.String()
		changed = true
	}
	if !changed {
		return nil
	}
	return writeFile(path, existing)
}

var _ = toml.Decode
