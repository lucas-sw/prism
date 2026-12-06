package main

import (
	"fmt"
	"go/format"
	"os"
	"path/filepath"
	"strings"
)

// scaffoldInit 生成最小工程骨架：go.mod / prism.toml / proto/。
func scaffoldInit(root, module string) error {
	if module == "" {
		return fmt.Errorf("module 不能为空")
	}
	gomod := filepath.Join(root, "go.mod")
	if _, err := os.Stat(gomod); os.IsNotExist(err) {
		content := fmt.Sprintf("module %s\n\ngo 1.21\n\nrequire (\n\tgithub.com/BurntSushi/toml v1.5.0\n\tgithub.com/lucas-sw/prism v0.1.0\n\tgoogle.golang.org/protobuf v1.31.0\n)\n", module)
		if err := writeFile(gomod, content); err != nil {
			return err
		}
	}
	if err := writeIfAbsent(filepath.Join(root, "prism.toml"), initialPrismTOML); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(root, "proto"), 0o755); err != nil {
		return err
	}
	fmt.Printf("✓ 已初始化工程 %s\n", module)
	fmt.Println("  下一步: prism add <service> --role=server")
	return nil
}

// scaffoldAdd 在 proto/<name>/ 下创建协议与契约模板。
func scaffoldAdd(root, name, role string, cache bool, addr string) error {
	if name == "" || strings.ContainsAny(name, `/\`) {
		return fmt.Errorf("服务名 %q 非法", name)
	}
	module, err := readModule(root)
	if err != nil {
		return err
	}
	dir := filepath.Join(root, "proto", name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	protoPath := filepath.Join(dir, name+".proto")
	if err := writeIfAbsent(protoPath, renderProtoTemplate(module, name)); err != nil {
		return err
	}
	tomlPath := filepath.Join(dir, name+".toml")
	if err := writeIfAbsent(tomlPath, renderServiceTOML(module, name, role, cache, addr)); err != nil {
		return err
	}
	fmt.Printf("✓ 已创建服务目录 proto/%s/\n", name)
	fmt.Println("  下一步: 编辑 .proto 与 .toml，然后执行 prism gen")
	return nil
}

// renderProtoTemplate 生成最小可用协议：登录 + 周期心跳。
func renderProtoTemplate(module, name string) string {
	pkg := strings.ToLower(name)
	return fmt.Sprintf(`// %s 协议定义。修改后执行 prism gen。
syntax = "proto3";

package %s;

option go_package = "%s/internal/api/%s;%sapi";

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
	pkg := strings.ToLower(name)
	if addr == "" {
		if role == "client" {
			addr = "127.0.0.1:19000"
		} else {
			addr = "127.0.0.1:19000"
		}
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

# 每个服务一节；键名即服务名（支持 [services.<alias>] proto = "<proto>" 复用协议）
# [services.ceis]
# listen = "127.0.0.1:19000"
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
		if formatted, err := format.Source([]byte(content)); err == nil {
			content = string(formatted)
		} else {
			return fmt.Errorf("gofmt %s: %w", path, err)
		}
	}
	return writeFile(path, content)
}
