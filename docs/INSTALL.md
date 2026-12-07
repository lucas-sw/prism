# 安装

Prism 由两部分组成：

| 组件 | 作用 | 安装方式 |
| --- | --- | --- |
| **库** `github.com/lucas-sw/prism` | 框架本体，被业务项目引用 | `go.mod` 加 require |
| **生成器** `protoc-gen-prism` | 读 TOML + proto，生成代码 | `go install` |

只需要 Go 和 protoc，没有 Node、没有 Docker、没有外部服务。

---

## 内网环境（推荐先读）

内网通常满足不了下面「一分钟安装」的两个前提：`raw.githubusercontent.com`
访问不到，`go install ...@latest` 也需要模块代理。**内网请直接用源码构建**：

```bash
git clone ssh://git@10.15.17.52:2222/dcpc/prism.git
cd prism
make cli && make plugin            # 产出 .bin/prism 与 .bin/protoc-gen-prism
export PATH="$PWD/.bin:$PATH"
prism doctor
```

逐条实测的完整流程见 [QUICKSTART.md](QUICKSTART.md)。

---

## 一分钟安装（可访问公网时）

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
protoc --version    # libprotoc 3.3.0 或更高
```

### 3. 安装 protoc-gen-go

protoc 生成 proto 消息代码用的官方插件：

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0   # 最低版本，可装更新版本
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
  ✓ protoc                 libprotoc 3.19.4
  ✓ protoc-gen-go          /Users/you/go/bin/protoc-gen-go
  ✓ protoc-gen-prism       /Users/you/go/bin/protoc-gen-prism
  ✓ prism 模块来源             默认 GitHub (github.com/lucas-sw/prism)
  ✓ GOPATH/bin 在 PATH 中

环境就绪，可以开始生成代码。
```

**`prism 模块来源`** 这一行反映 prism 自身模块从哪里获取：

| 显示 | 含义 |
| --- | --- |
| `默认 GitHub (github.com/lucas-sw/prism)` | 未配置 `prism proxy`，从 GitHub 拉取 |
| `本地目录 /path/to/prism` | 已配置本地源码，`init` 会写 `replace` |
| `http://… （可达）` | 已配置模块代理，探测可达 |
| `! … 不可达` | 配置的代理连不上（只提示，不阻断） |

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

或者本地开发时用 `replace` 指向克隆目录（推荐直接让 prism 帮你写）：

```bash
prism proxy /path/to/prism     # 之后 prism init 会自动写入 replace
```

等价的 `go.mod`：

```go
require github.com/lucas-sw/prism v0.0.0

replace github.com/lucas-sw/prism => ../prism
```

---

## 从零创建一个多服务项目

```bash
prism init example.com/myservice     # go.mod / main.go / prism.toml / internal/common
prism add myservice --role=server --cache --addr=127.0.0.1:19100
prism gen                            # protoc + 协议胶水 + internal/gen 装配层
```

生成的工程结构（目录即服务）：

```text
myservice/
├── main.go                 app.MustRun(ctx)
├── prism.toml              拓扑 / 端口 / 重连 / 缓存 / 日志
├── apps/myservice/
│   ├── app.go              极薄装配壳（service + controller）
│   ├── proto/              myservice.proto + myservice.toml + 生成胶水
│   └── controller/         入站处理，按业务拆文件
└── internal/
    ├── common/             全局基座（consts / vars / errors / utils）
    └── gen/{p,app}         全局门面 + 全局装配（100% 机生）
```

编写业务只需改两处：

```bash
vim apps/myservice/proto/myservice.proto   # 消息定义
vim apps/myservice/controller/controller.go # 处理逻辑（日志用 p.Log）
prism gen && go run .
```

运行期配置（端口/重连/缓存）在根目录 `prism.toml`；配置 `[ui] addr` 时本进程暴露只读端点
`GET /api/state`，面板交给 `prismtt serve -observe http://127.0.0.1:<ui.addr>/api/state`。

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

默认来源是 GitHub；内网拉不到时用 `prism proxy` 指定本地源码或内部模块代理：

```bash
prism proxy /path/to/prism              # 本地源码，offline 可用
# 或
prism proxy http://goproxy.<内网域名>     # 内部模块代理
```

然后重新 `prism init` 生成工程。等价的 `go.mod` 写法：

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
| protoc | 3.3 | ✅ | 编译 proto（`--go_opt` 自 3.3 引入） |
| protoc-gen-go | 1.31 | ✅ | 生成消息代码 |
| protoc-gen-prism | latest | ✅ | 生成协议胶水 |
| make | 任意 | 可选 | 简化构建命令 |
| protobuf runtime | 1.31 | 自动 | 由 go.mod 引入 |

无 Node.js、无 Python、无 Docker 依赖。
