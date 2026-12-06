# 安装

Prism 由两部分组成：

| 组件 | 作用 | 安装方式 |
| --- | --- | --- |
| **库** `github.com/lucas-sw/prism` | 框架本体，被业务项目引用 | `go.mod` 加 require |
| **生成器** `protoc-gen-prism` | 读 TOML + proto，生成代码 | `go install` |

只需要 Go 和 protoc，没有 Node、没有 Docker、没有外部服务。

---

## 一分钟安装

```bash
curl -fsSL https://raw.githubusercontent.com/lucas-sw/prism/main/scripts/install.sh | bash
```

脚本会检查依赖、安装工具、验证结果。卸载：删除 `$(go env GOPATH)/bin/protoc-gen-prism` 即可。

---

## 手动安装

### 1. 安装 Go

需要 **1.21 或更高**。

| 平台 | 命令 |
| --- | --- |
| macOS | `brew install go` |
| Ubuntu/Debian | `sudo apt install golang-go` |
| Windows | [go.dev/dl](https://go.dev/dl/) 下载安装包 |

验证：

```bash
go version    # go version go1.21.x
```

### 2. 安装 protoc

```bash
# macOS
brew install protobuf

# Ubuntu/Debian
sudo apt install -y protobuf-compiler

# Windows
# 从 https://github.com/protocolbuffers/protobuf/releases 下载 protoc-*-win64.zip
# 解压后把 bin/protoc.exe 加入 PATH
```

验证：

```bash
protoc --version    # libprotoc 3.21.x 或更高
```

### 3. 安装 protoc-gen-go

protoc 生成 proto 消息代码用的官方插件：

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0
```

### 4. 安装 protoc-gen-prism

```bash
go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest
```

> 本地开发（未发布到 Go proxy 时）：
>
> ```bash
> git clone git@github.com:lucas-sw/prism.git
> cd prism && make plugin    # 产出 .bin/protoc-gen-prism
> export PATH=$PWD/.bin:$PATH
> ```

### 5. 确认 PATH

`go install` 把二进制装到 `$(go env GOPATH)/bin`，需保证它在 PATH 中：

```bash
echo 'export PATH=$PATH:$(go env GOPATH)/bin' >> ~/.zshrc   # 或 ~/.bashrc
source ~/.zshrc
```

### 6. 自检

```bash
prism doctor
```

```
prism doctor  (darwin/arm64, go go1.21.5)

  ✓ go                     go version go1.21.5 darwin/arm64
  ✓ protoc                 libprotoc 3.21.12
  ✓ protoc-gen-go          /Users/you/go/bin/protoc-gen-go
  ✓ protoc-gen-prism       /Users/you/go/bin/protoc-gen-prism
  ✓ GOPATH/bin 在 PATH 中

环境就绪，可以开始生成代码。
```

缺什么会给出对应的修复命令，也可以一次补齐：

```bash
prism doctor -install
```

---

## 在业务项目中使用

Prism **不需要**全局安装到项目里。业务项目通过 `go.mod` 引用：

```bash
cd your-project
go get github.com/lucas-sw/prism@latest
```

或者本地开发时用 `replace` 指向克隆目录：

```go
// go.mod
require github.com/lucas-sw/prism v0.0.0

replace github.com/lucas-sw/prism => ../prism
```

---

## 从零创建一个协议项目

```bash
mkdir myservice && cd myservice

# 1. 写协议
cat > proto/myservice.proto <<'PROTO'
syntax = "proto3";
package myservice;
option go_package = "example.com/myservice/internal/pb/myservice;myservice";

message HelloReq  { string client_id = 1; }
message HelloAns  { string greeting = 1; }
PROTO

# 2. 写路由表
cat > proto/myservice.toml <<'TOML'
[prism]
roles   = ["client", "server"]
framing = "cmd16"

[service]
name = "myservice"
role = "server"
addr = "127.0.0.1:9000"

[[command]]
group      = "session"
initiator  = "client"
req_cmd    = 0x01
req_msg    = "HelloReq"
resp_cmd   = 0x81
resp_msg   = "HelloAns"
bind_field = "client_id"
TOML

# 3. 生成
protoc -I proto --go_out=. --go_opt=module=example.com/myservice \
       --descriptor_set_out=.protoc.desc --include_imports proto/myservice.proto
protoc-gen-prism -descriptor=.protoc.desc -config=proto/myservice.toml -role=server -out=.

# 4. 填业务
vim handler/session/handlers.go

# 5. 运行
go run ./cmd/server -config=proto/myservice.toml
```

配置了 `[ui] addr` 时，本进程只暴露只读端点 `GET /api/state`；要看面板请用 `prismtt serve -observe http://127.0.0.1:<ui.addr>/api/state`。

---

## 常见问题

### `protoc-gen-prism: command not found`

```bash
go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest
export PATH=$PATH:$(go env GOPATH)/bin
```

### `protoc-gen-prism: program not found or is not executable`

protoc 找不到插件。确认：

1. `protoc-gen-prism` 在 PATH 中（`which protoc-gen-prism`）
2. 或显式指定：`protoc --plugin=protoc-gen-prism=$(which protoc-gen-prism) ...`

### `go: module github.com/lucas-sw/prism: unrecognized import path`

`@latest` 需要模块已发布到 Go proxy。未发布时用本地克隆 + `replace`：

```go
replace github.com/lucas-sw/prism => ../prism
```

### `unknown keys [prism.roles]`

TOML 段名写错。生成期读 `[prism]`，运行时读 `[service]/[protocol]/[log]/[ui]`，两者都不能有拼写错误。
`[ui]` 只认 `addr`（写完即 `enabled = true`）与显式 `enabled`；它不再内置面板，只开观测端点。

### `framing "xxx" not implemented`

只支持 `cmd16`。其他分帧方式在生成期直接拒绝，不会静默降级。

### 端口被占用

```bash
lsof -i :9000        # 找到进程
# 或改 [service] addr 与 [ui] addr
```

---

## 环境要求汇总

| 组件 | 最低版本 | 必需 | 用途 |
| --- | --- | --- | --- |
| Go | 1.21 | ✅ | 编译框架与业务 |
| protoc | 3.21 | ✅ | 编译 proto |
| protoc-gen-go | 1.31 | ✅ | 生成消息代码 |
| protoc-gen-prism | latest | ✅ | 生成协议胶水 |
| make | 任意 | 可选 | 简化构建命令 |
| protobuf runtime | 1.31 | 自动 | 由 go.mod 引入 |

无 Node.js、无 Python、无 Docker 依赖。
