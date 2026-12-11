# Prism 目标架构

![目标架构](architecture-target.png)

从底层往上读：![从底层往上](architecture-bottomup.png)

> 目标设计，不是当前代码的自动快照。当前代码正在向这个方向迁移。

## 一、四个平面

```text
① 构建时     cmd/prism + internal/generate
② 运行时     pkg/net → wire → session → interaction → assembly
③ 可选/边缘  cache / db / jobs / httpproxy
④ 横切       trace / log / observe
```

构建时和运行时只通过**生成物**连接，不能互相 import。

## 二、目标目录

```text
prism/
├── cmd/
│   ├── prism/                 CLI：参数解析 + 调用
│   ├── httpproxy/             独立代理进程
│   └── httpproxy-selftest/    代理自测进程
│
├── internal/
│   └── generate/              构建时生成器
│       ├── ir/
│       ├── codec/
│       ├── emitter/
│       ├── codegen/
│       ├── sqlmodel/
│       ├── pipeline.go
│       └── sink.go
│
├── pkg/
│   ├── net/                   运行时 L1
│   ├── wire/                  运行时 L2
│   ├── session/               运行时 L3
│   ├── interaction/           运行时 L4
│   ├── assembly/              运行时组合根
│   ├── launcher/              启动顺序
│   ├── jobs/                  可选任务
│   ├── cache/                 可选
│   ├── db/                    可选
│   ├── log/                   横切
│   ├── observe/               横切
│   ├── trace/                 横切
│   └── httpproxy/             可选边缘子系统
│
├── archtest/
├── docs/
├── configs/
├── scripts/
└── go.mod
```

## 三、构建时

```text
cmd/prism
  → internal/generate
      → ir          契约归一化
      → codec       cmd16 / cmd32 / custom
      → emitter     纯内存 Artifact
      → codegen     GoFile / import / gofmt
      → sqlmodel    SQL → 表模型
      → pipeline    IR → emitter
      → sink        唯一落盘点
  → 生成工程：proto / app / services / main.go
```

规则：

```text
生成器不 import 运行时核心
生成物不 import 生成器
所有生成逻辑纯内存，只有 sink 写盘
```

## 四、运行时

```text
generated main / app/boot
  → pkg/launcher             启动顺序
  → pkg/assembly             Config + Blueprint → Runtime
  → pkg/interaction          Payload ↔ 消息 / Pipeline / Hook / Egress
  → pkg/session              连接 / 身份 / 配对 / lease
  → pkg/wire                 Frame / Codec
  → pkg/net                  TCP / UDP / FrameIO
```

| 层 | 包 | 职责 | 依赖 |
|---|---|---|---|
| L1 | `pkg/net` | 连接与字节 | 标准库 |
| L2 | `pkg/wire` | 分帧、Codec | 标准库 |
| L3 | `pkg/session` | 连接、身份、配对 | net / wire |
| L4 | `pkg/interaction` | 报文、Pipeline、Hook | protobuf |
| 组合 | `pkg/assembly` | 组装 Runtime | L1–L4 + cross |
| 启动 | `pkg/launcher` | 服务启动顺序 | 生成物注入 |

`pkg/assembly` 是唯一允许知道所有运行时层的组合根。

## 五、横切

```text
pkg/trace → pkg/log → pkg/observe
```

- `trace`：trace_id 生成与 ctx 传播；
- `log`：Builder + Sink；
- `observe`：Op / Hook / Do。

方向固定，不能反向。

## 六、可选/边缘

```text
pkg/cache   → log / observe / trace
pkg/db      → log / observe / trace
pkg/jobs    → interaction
pkg/httpproxy → log
```

可选能力不得反向依赖：

```text
pkg/net
pkg/wire
pkg/session
pkg/interaction
pkg/assembly
cmd/prism
```

## 七、httpproxy 子系统

```text
pkg/httpproxy/
├── contract/        Entry / Fetcher / Store / Observer
├── server/          HTTP / Range / proxy / files / upload
├── oss/             阿里云 OSS
├── cos/ obs/ kodo/ s3/
├── httporigin/ urlorigin/ fileorigin/
└── internal/
    ├── entry/
    ├── store/
    ├── worker/
    ├── bus/
    └── observe/
```

规则：

```text
server 不 import oss
oss 不 import server
public 不 import internal
bus/worker 只依赖 contract
```

## 八、依赖铁律

```text
build-time ↛ runtime core
optional   ↛ core
public     ↛ internal
server     ↛ driver
driver     ↛ server
```

只允许 `contract` 被所有层依赖。

## 九、可独立运行

| 包 | 测试方式 |
|---|---|
| `internal/generate/ir` | 纯 TOML → IR |
| `internal/generate/emitter` | 纯内存 Artifact |
| `pkg/net` | TCP / UDP |
| `pkg/wire` | 帧编解码 |
| `pkg/session` | fake transport |
| `pkg/interaction` | fake handler |
| `pkg/assembly` | fake Blueprint |
| `pkg/httpproxy/contract` | 无依赖 |
| `pkg/httpproxy/server` | fake Bus |
| `pkg/httpproxy/oss` | httptest |
| `pkg/httpproxy/internal/worker` | fake Fetcher / Store |
| `pkg/httpproxy/internal/bus` | fake Worker |
| `cmd/httpproxy-selftest` | 真实进程 |

## 十、迁移顺序

1. `httpproxy/contract`，切断 public → internal；
2. `fetch` 拆驱动；
3. `assembly` 按构建动作拆文件；
4. `interaction` / `session` 按职责拆文件；
5. 生成器路径、文档、archtest 同步；
6. 最后再考虑生成工程目录调整。
