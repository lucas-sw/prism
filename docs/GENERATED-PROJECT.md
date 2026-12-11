# 生成工程架构

`prism generate` 产出的工程分四层：协议、业务、装配、进程入口。

## 目标目录

```text
<project>/
├── main.go                    进程入口
├── go.mod
│
├── proto/<group>/
│   ├── *.proto                协议
│   ├── *.toml                 契约
│   └── *.sql                  可选表结构
│
├── internal/                  生成物，进程内私有
│   ├── pb/<group>/
│   │   ├── <group>.pb.go      protoc 生成
│   │   └── z_prism.go         命令号常量
│   └── boot/
│       ├── z_boot.go          全部服务注册
│       └── <svc>/
│           ├── z_codec.go     协议实现
│           └── z_run.go       New / Run / Stop / Ready
│
├── app/                       跨服务可见的进程内 API
│   ├── facade.go              package app，纯接口 + 全局指针
│   └── common/
│       └── log.go             package common
│
└── services/<svc>/            业务，首次生成后归用户
    ├── api.go                 服务对外能力
    ├── handler/
    │   ├── handler.go         业务结构体 + New（用户）
    │   ├── z_handler.go       入站分发表（生成）
    │   ├── z_session.go       出站会话（生成）
    │   ├── z_tasks.go         任务声明（生成）
    │   ├── z_timer.go         默认周期（首次生成，用户可改）
    │   ├── <msg>.go           一报文一个方法（首次生成，用户）
    │   └── <task>.go          一任务一个方法（首次生成，用户）
    ├── cache/                 可选
    ├── db/                    可选
    └── httpproxy/             可选
```

## 分层

从下往上：

```text
G0  proto/                    契约
      ↑
G1  internal/pb/              协议代码与命令号
      ↑
G2  services/<svc>/handler/   业务 Handler
      ↑
G3  services/<svc>/api.go     服务对外能力
      ↑
G4  app/                      跨服务纯接口
      ↑
G5  internal/boot/<svc>/      单服务装配
      ↑
G6  internal/boot/            全进程装配
      ↑
G7  main.go                   进程入口
```

旁路：

```text
services/<svc>/cache/
services/<svc>/db/
services/<svc>/httpproxy/
```

由 handler 使用，不属于主调用链。

## 依赖规则

```text
main             → internal/boot
internal/boot    → internal/boot/<svc> + pkg/launcher
internal/boot/<svc> → services/<svc>/handler + internal/pb + pkg/assembly
services/<svc>/api.go → handler
handler          → internal/pb + pkg/interaction + 本地工具
app              → 只声明接口/全局指针，不 import services/*
app/common       → 标准库
internal/pb      → protobuf，不 import services/*
```

禁止：

```text
handler → internal/boot
handler → services/<other>
app     → services/*
internal/pb → services/*
services/<svc> → services/<other>
```

## 为什么这样分

### `internal/pb`

- 只放协议；
- 被 handler 和 boot 使用；
- 不出现业务逻辑。

### `services/<svc>/handler`

- 只写业务；
- 依赖 pb 和 interaction；
- 不知道 boot、不知道其他服务。

### `services/<svc>/api.go`

- 只做“对外能力”门面；
- 直接委托 handler；
- 被 app 接口和 boot 注入引用。

### `app`

- 跨服务调用的稳定面；
- 只放接口和全局指针；
- 生成器禁止它 import `services/*`，避免环。

### `internal/boot/<svc>`

- 单服务组合根；
- 把 pb、handler、interaction、assembly 装起来；
- 暴露 New / Run / Stop / Ready。

### `internal/boot`

- 进程组合根；
- 只注册 launcher.Spec；
- 决定启动顺序交给 `pkg/launcher`。

### `main.go`

- 只处理信号和调用 `boot.MustRun`；
- 不写业务。

## 生成物归属

| 路径 | 归属 | 策略 |
|---|---|---|
| `internal/pb/**` | 生成 | 覆盖 |
| `internal/boot/**` | 生成 | 覆盖 |
| `app/**` | 生成 | 覆盖 |
| `services/<svc>/api.go` | public 时生成 / 否则用户 | 覆盖或首建 |
| `handler/handler.go` | 用户 | 首建 |
| `handler/z_*.go` | 生成 | 覆盖 |
| `handler/<msg>.go` | 用户 | 首建 |
| `handler/<task>.go` | 用户 | 首建 |
| `cache/cache.go` | 生成 | 覆盖 |
| `cache/key.go`、`cmodel.go` | 用户 | 首建 |
| `db/db.go` | 生成 | 覆盖 |
| `db/migrations/**` | 生成 | 覆盖 |
| `httpproxy/httpproxy.go` | 生成 | 覆盖 |

## 命名

```text
app/facade.go       package app
app/common/log.go   package common
```

目录名与 package 名一致；`app` 是跨服务门面的稳定接口层。
