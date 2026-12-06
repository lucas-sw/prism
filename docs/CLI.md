# prism CLI：目录即服务

`cmd/prism` 是多服务编排器；`cmd/protoc-gen-prism` 只负责单协议胶水生成。

## 快速开始

```bash
prism init example.com/demo          # go.mod + prism.toml + proto/
prism add ceis --role=server --cache --addr=127.0.0.1:19000
prism add ogcp --role=client --addr=127.0.0.1:19000
prism gen                            # 生成 + 装配 + 红线检查
prism check                          # 只跑隔离检查
go run .
```

## 生成结构

```text
<project>/
├── prism.toml                    运行期配置（日志 + 各服务地址/缓存）
├── main.go                       [首次] app.MustRun()
├── proto/<svc>/
│   ├── <svc>.proto               用户维护：消息
│   └── <svc>.toml                用户维护：role / routes / cache
└── internal/
    ├── api/<proto>/
    │   ├── <proto>.pb.go         protoc 生成
    │   └── prism.pb.go           协议胶水（合并单文件，无 z_ 前缀）
    ├── app/run.go                顶层装配器（唯一 import p 与 service/* 的包）
    ├── p/
    │   ├── prism.go              全局门面：Log / Svc<Name> / Init / Close / ResetForTest
    │   ├── <svc>_api.go          [首次] 跨服业务接口
    │   └── p.go                  [首次] 用户自定义全局对象
    └── service/<svc>/<svc>.go    [首次] 独立服务包
```

## 关键行为

| 行为 | 说明 |
| --- | --- |
| 覆盖生成 | `main.go` 之外的 `internal/p/prism.go`、`internal/app/run.go` 每次覆盖 |
| 仅首次 | `main.go`、`internal/p/p.go`、`internal/p/<svc>_api.go`、`internal/service/<svc>/*` |
| 顺序稳定 | 协议与服务按名称字典序处理，Git diff 可复现 |
| 删除保护 | 协议目录移除后清理 `internal/api/<old>/`，但保留 `internal/service/<old>/` 并告警 |
| 同协议多实例 | `[services.<alias>] proto = "<proto>"` 可派生多个服务实例 |

## 跨服访问

```go
// internal/service/ceis/ceis.go
func (s *Service) OnStart(ctx context.Context) error {
    p.SvcCeis.Cache.SetString("ready", "1")     // 该服务自己的缓存
    var _ = p.SvcOgcp.API                        // 其他服务的业务接口
    p.SvcOgcp.Out.Session().LoginReq(ctx, ...)   // 其他服务的协议出站
    return nil
}
```

## 隔离红线（prism check）

1. `internal/service/<A>` 不得 import 其他 `internal/service/<B>`
2. `internal/p` 不得 import `internal/service/*` 与 `internal/app`
3. `internal/infra/*` 不得 import `internal/p`、`internal/service/*`、`internal/app`

违规返回非零退出码，CI 可直接拦截。

## 装配时序（internal/app/run.go）

1. 加载 `prism.toml`、初始化 Logger
2. 构建各服务：cache（可选）→ Runtime + Out → 业务实例（此时不监听不拨号）
3. 一次性 `p.Init(...)` 冻结全部 `Svc<Name>`
4. 按序调用可选 `OnStart`，再注册各服务 Handler
5. 并发启动 Runtime：server 失败致命（cancel 全局退出），client 自愈；退出时先停 Runtime，再 `OnStop`，最后 `p.Close()`
