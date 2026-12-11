# Prism 整体分层设计

Prism 不是一条 L1–L7，而是 5 个平面：

```text
① 构建时（build-time）
② 框架运行时（runtime）
③ 生成工程（generated project）
④ 横切（cross-cutting）
⑤ 可选 / 边缘（optional / edge）
```

## ① 构建时

```text
B4  cmd/prism
       ↑
B3  internal/generate/pipeline + protoc + sink
       ↑
B2  internal/generate/emitter
       ↑
B1  internal/generate/{ir,codec,codegen,sqlmodel}
       ↑
B0  标准库 + protoc
```

| 层 | 目录 | 职责 |
|---|---|---|
| B0 | 标准库 / protoc | 解析、编译 |
| B1 | `ir` | TOML → Project |
| B1 | `codec` | 线格式驱动 |
| B1 | `codegen` | GoFile |
| B1 | `sqlmodel` | SQL → 表模型 |
| B2 | `emitter` | Project → Artifact，纯内存 |
| B3 | `pipeline` / `protoc` / `sink` | 编排、外部进程、落盘 |
| B4 | `cmd/prism` | 参数解析 |

规则：

```text
构建时不 import 运行时
运行时也不 import 构建时
只通过生成物连接
```

## ② 框架运行时

从下往上：

```text
R6  generated boot / services
       ↑
R5  pkg/assembly
       ↑
R4  pkg/interaction
       ↑
R3  pkg/session
       ↑
R2  pkg/wire
       ↑
R1  pkg/net
```

| 层 | 包 | 职责 | 依赖 |
|---|---|---|---|
| R1 | `pkg/net` | TCP / UDP / FrameIO | 标准库 |
| R2 | `pkg/wire` | Frame / Codec | net 以下 |
| R3 | `pkg/session` | 连接、身份、配对、lease | net / wire |
| R4 | `pkg/interaction` | 报文、Pipeline、Hook、Egress | protobuf |
| R5 | `pkg/assembly` | Config + Blueprint → Runtime | R1–R4 + cross |
| R6 | 生成物 | boot / handler | assembly + interaction |

`pkg/assembly` 是框架运行时唯一允许知道所有层的组合根。

## ③ 生成工程

```text
G7  main.go
       ↑
G6  internal/boot/
       ↑
G5  internal/boot/<svc>/
       ↑
G4  app/
       ↑
G3  services/<svc>/api.go
       ↑
G2  services/<svc>/handler/
       ↑
G1  internal/pb/<group>/
       ↑
G0  proto/
```

| 层 | 路径 | 职责 |
|---|---|---|
| G0 | `proto/` | TOML / proto / SQL |
| G1 | `internal/pb` | 消息 + 命令号 |
| G2 | `services/*/handler` | 业务 |
| G3 | `services/*/api.go` | 服务对外能力 |
| G4 | `app/` | 跨服务纯接口 |
| G5 | `internal/boot/<svc>` | 单服务装配 |
| G6 | `internal/boot` | 进程装配 |
| G7 | `main.go` | 信号 + 入口 |

规则：

```text
handler 不 import boot
handler 不 import 其他 services
app 不 import services/*
internal/pb 不 import services/*
services 不互相 import
```

## ④ 横切

```text
X3  pkg/observe
       ↑
X2  pkg/log
       ↑
X1  pkg/trace
```

```text
trace → log → observe
```

不能反向。

## ⑤ 可选 / 边缘

```text
pkg/cache    内存 KV
pkg/db       SQLite + Query
pkg/jobs     可持久化任务
pkg/httpproxy 独立边缘代理
cmd/httpproxy
cmd/httpproxy-selftest
```

规则：

```text
optional ↛ core
```

## 总依赖图

```text
构建时：
cmd/prism → internal/generate → generated project

运行时：
main → boot → assembly → interaction → session → wire → net

横切：
observe → log → trace

可选：
cache / db / jobs / httpproxy → cross 或下层
```

## 全局铁律

```text
build-time ↛ runtime
runtime ↛ build-time
optional ↛ core
public ↛ internal
server ↛ driver
driver ↛ server
handler ↛ boot
services ↛ services
app ↛ services
```

## 当前状态

已落地：

```text
gen → generate
httpproxy/contract
httpproxy/httputil
server / oss / httputil 不依赖 internal
session/peer 拆分
assembly/bootstrap 拆分
generate/emitter 拆分
protoc 集中到 generate/protoc.go
```

已完成：

```text
httpproxy 驱动全部拆成 public 包
Config 去掉 internal 类型别名
Observer.State 事件已上报
生成工程 app/facade.go
```
