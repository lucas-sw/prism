# prism CLI：目录即服务

`cmd/prism` 是**唯一的二进制**：脚手架、编排器与代码生成器都在里面。

```text
prism gen
  ├─ 1. 读 contracts/（唯一配置源，旧的 apps/ 扫描已移除）
  ├─ 2. exec protoc → .pb.go + 临时 descriptor（os.TempDir，读完即删）
  └─ 3. 进程内把 (Route, FileDescriptorSet) 交给 internal/gen → 协议胶水 + 四层目录
```

生成过程**不使用任何外部插件二进制**：既没有 `protoc-gen-prism`，
也不会落任何中间 `.toml`——契约只存在于 `contracts/`。

**`go_package` 由 prism 注入**：`internal/pb/<group>/` 的路径与 `<group>pb` 包名
通过 `--go_opt=M<group>.proto=<module>/internal/pb/<group>;<group>pb` 传给 protoc，
契约里的 `.proto` **不必写 `option go_package`**（写了也会被覆盖）。

## 快速开始

```bash
prism proxy /path/to/prism                       # 可选：指定 prism 模块来源（默认 GitHub）
prism init demo -m example.com/demo             # 在 ./demo 初始化：go.mod / main.go / internal/common
# 写 contracts/<group>/ 三件套（proto + server.toml + client.toml）
prism gen                                       # 协议胶水 + apps/<app>/internal 四层 + 隔离检查
prism check                                     # 只跑 5 条隔离红线
go run .
```

## `prism init`：初始化工程

```text
prism init [dir] [-m|--module <go-module>]
```

| 参数 | 必填 | 含义 |
| --- | --- | --- |
| `[dir]` | 否 | **工程落盘目录**，默认 `.`；不存在时逐级创建 |
| `-m` / `--module` | 否 | 写进 `go.mod` 的 **module**；省略时取目录基名 |
| `-proto` / `-toml` | 否 | 只选定 `contracts/` 下的部分契约（默认全扫） |

目录与模块是两个独立概念，`init` 不再从位置参数猜 module：

```bash
prism init                          # 在当前目录初始化，module = 当前目录名
prism init opss                      # 创建 ./opss 并在其中初始化，module = opss
prism init ./services/opss           # 多级目录同样适用
prism init opss -m example.com/opss  # 目录与 module 分别指定
```

**防误用**：位置参数看起来像 Go module 路径（`github.com/...`、`example.com/...`）
时直接拒绝，不会创建 `github.com/acme/opss/` 这样的目录：

```text
✗ init 失败: [init:arg] "github.com/acme/opss" 看起来像 Go module 路径
  -> Hint: 请使用：prism init <目录名> -m <module>
```

### 目标目录三种状态

| 目标目录 | 行为 |
| --- | --- |
| 不存在 / 空 | 生成骨架（`go.mod` / `main.go` / `internal/common`） |
| 已有 `contracts/` 契约 | 先校验全部契约，再生成骨架（校验失败不落盘） |
| 有内容但没有 `contracts/` | 报错并给出 Hint，不猜用户意图 |

`contracts/` 存在但还没写契约是正常中途状态（首次 `init` 之后就是这样），照样只补骨架。

### module 的来源

| 情况 | 取值 |
| --- | --- |
| 已有 `go.mod` | 沿用文件里的 module；`-m` 与之冲突时提示「`-m` 未生效」，绝不改写 |
| 未传 `-m` | 目录基名，如 `prism init opss` → `module opss` |
| 传了 `-m` | `-m` 的取值，写进 `go.mod` |

### 输出约定

```text
✓ 初始化完成
  目录    /home/lucas/workspace/opss
  模块    example.com/opss
          由 -m 指定

  新创建（6）：
    go.mod
    main.go
    internal/common/consts.go
    …

  模块来源：
    go.mod 已写入 replace → /path/to/prism

  契约（2）：
    contracts/dcps/dcps.client.toml  client proto=contracts/dcps/GCU_DCPS_OPSS.proto
    contracts/dcps/dcps.server.toml  server proto=contracts/dcps/GCU_DCPS_OPSS.proto

  下一步：
    1) cd opss
    2) prism gen    生成协议胶水与四层目录
    3) go mod tidy
    4) prism run    启动
```

- 所有文件路径都相对工程根目录；顶部固定给出绝对**目录**与**模块**。
- 已存在的文件列在 `已存在（跳过）`，不会被同时声称「已创建」。
- `dir` 不是当前目录时，下一步第 1 步先 `cd`。
- 已写入本地 `replace`（`prism proxy <本地目录>`）时，不再提示 `go get prism`。

## `prism proxy`：prism 自身模块来源

不内置任何第三方代理地址，默认从 GitHub（`github.com/lucas-sw/prism`）获取。

| 用法 | 效果 |
| --- | --- |
| `prism proxy` | 显示当前设置与配置文件路径 |
| `prism proxy <本地目录>` | 该目录须含 `go.mod`；`prism init` 会写入 `replace` |
| `prism proxy <http(s) 地址>` | 视为 Go 模块代理，由 `GOPROXY` 拉取，不写 `replace` |
| `prism proxy --unset` | 清除设置，恢复默认 GitHub |

配置保存在 `~/.config/prism/config.toml`（用户级，遵循 `XDG_CONFIG_HOME`）。

## `prism config`：契约校验

校验 `config/` 下的多 TOML 契约（proto 可被多端复用）。

| 用法 | 效果 |
| --- | --- |
| `prism config check` | 校验 `config/` |
| `prism config check -dir cfg` | 指定目录 |
| `prism config -h` | 帮助 |

校验项：

| # | 规则 |
| --- | --- |
| 1 | 每份契约的 `app` / `type` / `port` / `[[group]]` 合法 |
| 2 | `app` 名全局唯一 |
| 3 | `(type, port)` 组合全局唯一 |
| 4 | `proto` 指向的文件存在（路径相对该 TOML） |
| 5 | client 的 `target` 指向已声明的 server |
| 6 | `depends` 指向已声明的 app |
| 7 | `depends` 无循环依赖 |

通过时输出拓扑排序后的启动顺序（被依赖者优先）。

## `prism doc`：内置文档

文档（含本文件）已嵌入 `prism` 二进制，**不依赖源码目录与网络**。

| 用法 | 效果 |
| --- | --- |
| `prism doc web` | 在 `127.0.0.1:8099` 启动文档服务 |
| `prism doc web -addr 0.0.0.0:8099` | 换地址/端口；`0.0.0.0` 允许他人访问 |
| `prism doc export <目录>` | 导出静态站（`index.html` + 每篇一个 `.html`） |
| `prism doc -h` | 帮助 |

服务路由：

| 路径 | 内容 |
| --- | --- |
| `/` | 文档首页 |
| `/doc/<file>.md` | 渲染后的页面 |
| `/raw/<file>.md` | Markdown 原文 |

## 生成结构

```text
<project>/
├── main.go                     [首次] app.MustRun(ctx)
├── prism.toml                  [首次] 拓扑 / 端口 / 重连 / 缓存 / 日志
├── apps/
│   ├── <svc>/
│   │   ├── app.go              [首次] 极薄装配壳（service + controller + 生命周期）
│   │   ├── proto/              [首次 proto/.toml，之后 .pb.go/_prism.go 每次生成]
│   │   ├── controller/         [首次] 协议入站层（按业务拆文件）
│   │   ├── api/                [按需自建] 跨服契约 type API interface
│   │   ├── service/            [按需自建] 重业务引擎子包
│   │   └── utils/              [按需自建] 本服私有工具
│   └── <alias>/                派生实例：仅 app.go + controller/，无 proto/
└── internal/
    ├── common/                 [首次] consts / vars / errors / utils
    └── gen/                    [100% 生成] rm -rf 后可完整重建
        ├── p/prism.go          全局门面 p.Log / p.Svc<Name>
        └── app/run.go          全局装配、启停时序与优雅退出
```

## 覆盖策略

| 类别 | 行为 |
| --- | --- |
| `internal/gen/**` | 每次覆盖；内容一致则跳过（不改 mtime） |
| `main.go`、`prism.toml`、`internal/common/*`、`apps/*/app.go`、`controller/*` | 仅首次生成，绝不覆盖用户修改 |
| 排序 | 协议与服务按名称字典序，产物稳定 |

## 跨服协作

```go
// 跨服接口：apps/ceis/api/api.go 声明 type API interface{...}
// 重新 prism gen 后由句柄暴露，controller 实现（可委托 service/ 引擎）
if err := p.SvcCeis.API.SendToDevice(ctx, dev, "reboot"); err != nil { ... }

// 跨服发协议包
p.SvcOgcp.Out.Telemetry().ForwardReq(ctx, req)

// 跨服读写缓存（目标服务需在 prism.toml 开启 cache）
p.SvcCeis.Cache.Get("report:" + dev)
```

## 隔离红线（`prism check`）

| # | 规则 |
| --- | --- |
| 1 | `internal/common` 不得 import `apps/*` 或 `internal/gen/*` |
| 2 | `apps/<svc>/proto` 只允许标准库、protobuf、`pkg/*` 与其他 `apps/*/proto`（派生角色胶水） |
| 3 | `apps/<svc>/api` 不得 import `internal/gen/*` 或 `apps/*` 业务包（允许 `apps/*/proto`、`internal/common`） |
| 4 | `apps/<svc>` 业务层不得 import `apps/<app>/internal/bootstrap` 或其他服务业务包（跨服白名单 `apps/<other>/{proto,api}`） |
| 5 | `apps/<app>/internal/gen/p` 不得 import `apps/<app>/internal/bootstrap` 或 `apps/*` 业务包（放行 `proto`/`api`） |

## 装配时序（`apps/<app>/internal/bootstrap/run.go`）

1. 加载 `prism.toml`；显式注入的 logger 优先
2. 构建各服务：cache（可选）→ Runtime + Out → 服务实例（不监听、不拨号）
3. `p.Init(...)` 冻结全局门面（`initMu` 互斥，`Close` 后允许重新 `Init`）
4. 按序调用 `OnStart`，再注册各服务 Handler
5. 先同步启动全部 server（监听就绪），再并发启动 client 拨号；退出时先停 Runtime，再 `OnStop`，最后 `p.Close()`
