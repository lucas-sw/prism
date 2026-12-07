<div align="center">

<img src="docs/logo.png" width="88" height="88" alt="Prism">

# Prism

**声明式二进制协议框架：一份 `.proto` + TOML 契约，生成 Go 双端协议胶水，并以「目录即服务」组装工程。**

[![CI](https://github.com/lucas-sw/prism/actions/workflows/ci.yml/badge.svg)](https://github.com/lucas-sw/prism/actions/workflows/ci.yml)
[![Go](https://img.shields.io/github/go-mod/go-version/lucas-sw/prism)](https://github.com/lucas-sw/prism/blob/main/go.mod)
[![License](https://img.shields.io/github/license/lucas-sw/prism)](LICENSE)

[简体中文](README.zh-CN.md) · [English](README.md) · [架构文档](docs/ARCHITECTURE.md)

</div>

---

## 定位：做什么 / 不做什么

**负责**：帧编解码与命令路由、请求应答配对（支持每命令流水号）、
客户端拨号重连与服务端监听/身份绑定、协议胶水生成、工程脚手架，
以及服务之间编译期强制的依赖隔离。

**不负责**：服务发现、消息队列、业务编排、工作流引擎、通用协议网关。
这些属于业务代码或独立基础设施。

## 快速开始

> **内网用户请先看 [docs/USAGE.md](docs/USAGE.md)**：那里是逐条实测过的
> 从零流程，包含依赖代理、`replace`、命令表白名单等内网必踩的点。

```bash
# 1. 获取源码并构建工具（内网推荐：不依赖模块代理）
git clone ssh://git@10.15.17.52:2222/dcpc/prism.git && cd prism
make cli && make plugin
export PATH="$PWD/.bin:$PATH"
prism doctor                      # 自检工具链
prism doc web                     # ★ 打开 http://127.0.0.1:8099 阅读全部文档
# 文档已嵌入二进制，离线可用；详见 docs/USAGE.md 与 docs/INSTALL.md
```

### 备注：用 `go install` 安装（GitLab 源）

本仓库的**模块路径是 `github.com/lucas-sw/prism`**，但实际托管在 GitLab。
`go install` 要求两者一致，因此直接安装会失败：

```
go: github.com/lucas-sw/prism/cmd/prism@main: unrecognized import path
```

用 git 的 `insteadOf` 把模块路径重写到 GitLab 即可。**一次性配置**：

```bash
# ① 声明为私有模块（跳过 proxy 与 sumdb 校验）
go env -w GOPRIVATE=github.com/lucas-sw/prism
go env -w GONOSUMDB=github.com/lucas-sw/prism

# ② 告诉 git：这个模块路径实际在 GitLab
git config --global url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf \
    "https://github.com/lucas-sw/prism"
```

然后安装：

```bash
go install github.com/lucas-sw/prism/cmd/prism@v0.0.1
go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@v0.0.1

prism version
prism doc web          # 打开 http://127.0.0.1:8099
```

> 已发布 tag `v0.0.1`，可改用 `@latest` 取最新版本，或 `@<commit>` 固定到某次提交。

**安装版生成新工程时**，`go.mod` 里没有 prism 的版本（仓库无 tag，不能写死），
`prism init` 会提示执行一次：

```bash
go get github.com/lucas-sw/prism@v0.0.1
```

**撤销**（如果以后要从真 GitHub 拉这个仓库）：

```bash
git config --global --unset url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf
go env -u GOPRIVATE GONOSUMDB
```

> **注意**：`insteadOf` 是全局生效的——配置后这台机器上**任何**访问
> `github.com/lucas-sw/prism` 的 git 操作都会转到 GitLab。

```bash
# 2. 生成工程 → 加一个服务 → 生成 → 检查 → 运行
prism init example.com/demo
prism add echo --role=server --addr=127.0.0.1:19400
prism gen
prism check
go run .
```

你只需要写「契约」和「控制器」这两处：

```toml
# apps/echo/proto/echo.toml —— 编译期契约
[prism]
roles   = ["server"]
framing = "cmd16"
name    = "echo"

[[command]]
group     = "telemetry"
initiator = "client"
req_cmd   = 0x10
req_msg   = "EchoReq"
resp_cmd  = 0x90
resp_msg  = "EchoAns"
```

```go
// apps/echo/controller/controller.go —— 业务只需 4 行
func (c *Controller) EchoReq(ctx *interaction.Context, req *echopb.EchoReq) (*echopb.EchoAns, error) {
	return &echopb.EchoAns{Payload: req.GetPayload(), Length: uint32(len(req.GetPayload()))}, nil
}
```

运行期配置（端口、重连、缓存、日志级别）在根目录 `prism.toml`，
生成代码不写死任何部署参数。

## 一次收发的链路

```text
业务                      L4 交互                     L3 会话
p.SvcPeer.Out.Telemetry() 生成的 codec + 流水号     按 (cmd, seq) 配对
      │                         │                        │
      └──► Egress.Call ─────────┴──► 写 ──► L2 分帧 ──► L1 传输 ──► TCP
                                                                     │
入站：L1 传输 ──► L2 定位命令号 ──► L3（应答唤醒） ──► L4 Pipeline
                                                        │
                                    解码 ──► Handler ──► 编码应答
```

codec、命令号常量与 Handler 接口都由 descriptor + TOML 生成，
热路径上没有反射。

## 核心工程模型：目录即服务

```text
demo/
├── main.go                      app.MustRun(ctx)                    [首次生成]
├── prism.toml                   拓扑 / 端口 / 重连 / 缓存 / 日志      [首次生成]
├── apps/                        一个目录 = 一个自包含服务
│   ├── echo/
│   │   ├── app.go               极薄装配壳                           [首次生成]
│   │   ├── proto/               echo.proto + echo.toml [手写]
│   │   │                        echo.pb.go + echo_prism.go [生成]
│   │   ├── controller/          入站处理，按业务拆文件                [手写]
│   │   ├── api/                 [按需] 跨服契约                     [手写]
│   │   ├── service/             [按需] 重业务引擎子包                [手写]
│   │   └── utils/               [按需] 本服私有工具                  [手写]
│   └── echo_backup/             派生实例：仅 app.go + controller/
└── internal/
    ├── common/                  consts / vars / errors / utils        [首次生成]
    └── gen/                     100% 机生，可 rm -rf 后重建           [生成]
        ├── p/prism.go           全局门面 p.Log / p.Svc<Name>
        └── app/run.go           全局装配、启停时序与优雅退出
```

关键特性：

- **纯净 `.proto`，声明式 TOML。** 不写自定义 proto option；命令号、方向、
  身份绑定与周期任务都写在同目录 `<svc>.toml`。
- **默认轻服务。** 脚手架只生成 `app.go` + `controller/` + `proto/`；
  `api/`、`service/`、`utils/` 按需自建，不预生成空抽屉。
- **派生实例。** `prism add iot-edge --role=client --proto=iot-core`
  让一份协议同时产出双端：基础端包提供消息类型，派生端得到对侧专属胶水并重导出类型。
- **单向依赖 DAG。** `prism check` 静态校验 5 条红线
  （`main → internal/gen/app → apps/<svc> → internal/gen/p → apps/<svc>/{proto,api}`）。
- **幂等生成。** `prism gen` 统一 `go/format`，内容一致不重写（保留 mtime），
  且绝不覆盖 `main.go`、`prism.toml`、`apps/*/app.go`、`controller/*`、`internal/common/*`。
- **可选基础设施是横向的。** L1–L5（`pkg/net`、`pkg/frame`、`pkg/session`、
  `pkg/interaction`、生成器）不依赖 `pkg/cache`、`pkg/db`、`pkg/assembly`，
  仅 L6 装配层与 L7 业务层按需使用。

## 示例工程

| 示例 | 展示内容 | 命令 |
| --- | --- | --- |
| [`example/single-service`](example/single-service/) | 最小 `echo` 服务：一份协议 + 一个控制器 | `make build` / `make check` / `make regen` |
| [`example/multi-service`](example/multi-service/) | 重服务（`api/` + 多文件 `controller/` + `service/` 引擎 + `utils/`）、轻客户端、派生备实例 | `make build` / `make check` / `make regen` |

两个示例的结构均由 CLI 生成，手写部分只有业务文件。

## 文档导航

| 文档 | 内容 |
| --- | --- |
| [docs/USAGE.md](docs/USAGE.md) | **主文档**：0.Quickstart / 1.简介 / 2.关键字含义 / 3.Usage 逐场景操作 |
| [docs/INSTALL.md](docs/INSTALL.md) | 安装 `prism` / `protoc` / `protoc-gen-go` / `protoc-gen-prism` |
| [docs/CLI.md](docs/CLI.md) | `init` / `add` / `gen` / `check` / `proxy` / `doctor` 命令参考 |
| [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) | L1–L7 分层、依赖 DAG、可选基础设施定位 |
| [docs/PARADIGM.md](docs/PARADIGM.md) | 工程范式：N 个 service 单进程装配、四层职责、增量规则 |
| [docs/LAYOUT.md](docs/LAYOUT.md) | 目录逐文件清单与所有权速查 |
| [docs/PATTERNS.md](docs/PATTERNS.md) | 实战模式：双端协议、临时对接 X/Y 与下线清单 |
| [docs/RELEASE.md](docs/RELEASE.md) | 发布流程：验收、CHANGELOG、打 tag、验证 |
| [docs/VERIFY.md](docs/VERIFY.md) | 验收流程：`make verify` 的八类检查 |
| [CHANGELOG.md](CHANGELOG.md) | 版本更新记录 |

## 开发与测试

```bash
make cli          # 构建 .bin/prism
make plugin       # 构建 .bin/protoc-gen-prism
go test ./... -race
go vet ./...
make arch         # archtest：分层与隔离断言
```

仓库结构：`pkg/{net,frame,session,interaction,assembly,cache,db}`、
`cmd/{prism,protoc-gen-prism}`、`archtest/`、`example/`、`docs/`。

## 许可

[MIT](LICENSE) © 2026 lucas-sw
