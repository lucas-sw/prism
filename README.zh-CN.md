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

prism version
prism doc web          # 打开 http://127.0.0.1:8099
```

> 已发布 tag `v0.0.1`，可改用 `@latest` 取最新版本，或 `@<commit>` 固定到某次提交。

**安装版生成新工程时**，`go.mod` 里没有 prism 的版本（仓库无 tag，不能写死），
`prism init` 会在「下一步」提示执行一次 `go get github.com/lucas-sw/prism@latest`
（已用 `prism proxy` 指向本地源码并写入 `replace` 时不会提示）。

**撤销**（如果以后要从真 GitHub 拉这个仓库）：

```bash
git config --global --unset url."ssh://git@10.15.17.52:2222/dcpc/prism".insteadOf
go env -u GOPRIVATE GONOSUMDB
```

> **注意**：`insteadOf` 是全局生效的——配置后这台机器上**任何**访问
> `github.com/lucas-sw/prism` 的 git 操作都会转到 GitLab。

```bash
# 2. 生成工程 → 写 contracts/echo/ 契约 → 生成 → 检查 → 运行
prism init demo -m example.com/demo
# 写 contracts/echo/{echo.proto, echo.server.toml}
prism gen
prism check
go run .
```

你只需要写「契约」和「控制器」这两处：

```toml
# contracts/echo/echo.server.toml —— 编译期契约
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

## 内置文档服务

```bash
prism doc web
```

```
prism 文档服务已启动

  打开   http://127.0.0.1:8099
  停止   Ctrl+C
```

浏览器打开即阅读全部文档（使用手册、命令参考、工程范式、验收与发布流程）。

- **文档已嵌入 `prism` 二进制** —— 不需要源码目录，不需要网络，内网离线可用
- 自带极简 Markdown 渲染，零第三方依赖
- 支持导出静态站点，可放到任意静态服务器

| 命令 | 用途 |
| --- | --- |
| `prism doc web` | 本机 `8099` 启动 |
| `prism doc web -addr 0.0.0.0:8099` | 允许同网段访问 |
| `prism doc export ./site` | 导出静态站（`index.html` + 每篇一个 `.html`） |
| `prism doc -h` | 查看帮助 |

服务路由：

| 路径 | 内容 |
| --- | --- |
| `/` | 文档首页（卡片导航） |
| `/doc/<file>.md` | 渲染后的页面 |
| `/raw/<file>.md` | Markdown 原文 |

## 架构

<p align="center">
  <img src="docs/architecture.svg" alt="Prism 架构：L1–L7 单向分层" width="860">
</p>

七层**单向**依赖：L(n) 只依赖 L(n-1)，由 `archtest` 用 `go list -deps` 强制断言。

| 层 | 包 | 职责 |
| --- | --- | --- |
| L1 传输 | `pkg/net` | 字节流 ↔ 完整帧，TCP / 进程内；不认识命令号 |
| L2 分帧 | `pkg/frame` | 帧体 → `(cmd, payloadStart)`，零拷贝；禁止 import protobuf |
| L3 会话 | `pkg/session` | 连接、身份绑定、请求/应答配对 |
| L4 交互 | `pkg/interaction` | Context、Pipeline、Egress、Scheduler、Hook |
| L5 生成 | `internal/gen`（由 `prism gen` 进程内调用） | descriptor + `contracts/` 契约 → 协议胶水 |
| L6 装配 | `pkg/assembly` | 配置 + 生成物 → Runtime（Build 不联网） |
| L7 业务 | `apps/<service>` | 你的业务代码 |

`pkg/cache` 与 `pkg/db` 是**横向可选**基础设施，与通信栈平行：
L1–L5 不得 import 它们，它们也不得反向依赖通信核心，两者均可独立复用。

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
  身份绑定与周期任务都写在 `contracts/<group>/*.toml`。
- **默认轻服务。** `prism gen` 只生成 `app.go` + `controller/` + `service/`；
  `api/`、`utils/` 按需自建，不预生成空抽屉。
- **同协议双端。** `contracts/<group>/` 下同时放 `.server.toml` 与 `.client.toml`，
  一份协议产出 server 与 client 两套胶水（`internal/pb/<group>/{server,client}/`）。
- **单向依赖 DAG。** `prism check` 静态校验 5 条红线
  （`main → apps/<app>/internal/bootstrap → apps/<svc> → apps/<app>/internal/gen/p → apps/<svc>/{proto,api}`）。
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
| [docs/GUIDE.md](docs/GUIDE.md) | **用户指南**：五分钟跑通、四个场景、组合速查 |
| [docs/TOML.md](docs/TOML.md) | **TOML 关键字教程**：契约与运行期配置逐项说明 |
| [docs/USAGE.md](docs/USAGE.md) | **主文档**：0.Quickstart / 1.简介 / 2.关键字含义 / 3.Usage 逐场景操作 |
| [docs/INSTALL.md](docs/INSTALL.md) | 安装 `prism` / `protoc` / `protoc-gen-go` |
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
make cli          # 构建 .bin/prism（生成器已内置）
go test ./... -race
go vet ./...
make arch         # archtest：分层与隔离断言
```

仓库结构：`pkg/{net,frame,session,interaction,assembly,cache,db}`、
`cmd/prism`、`internal/gen`、`archtest/`、`example/`、`docs/`。

## 许可

[MIT](LICENSE) © 2026 lucas-sw
