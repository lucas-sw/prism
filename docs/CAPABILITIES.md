# 框架能力梳理

> 一页看清 Prism 有什么、在哪一层、怎么用、不做什么。
>
> 配图：![分层架构](capabilities-layers.png) · ![关键字映射](capabilities-contract.png)
> （生成脚本：`scripts/diagram_capabilities.py`）

![分层架构](capabilities-layers.png)

![关键字 → 生成物](capabilities-contract.png)

## 一、分层与依赖

```text
                    ┌──────────────────────────────────────────────┐
   L7  业务         │ services/<svc>/handler/<file>.go             │  手写
                    │        api.go   store/   handler/session.go  │
                    └───────────────┬──────────────────────────────┘
                                    │ 只依赖生成物与运行时
                    ┌───────────────▼──────────────────────────────┐
   L6  装配         │ pkg/assembly   配置 + 生成物 → Runtime       │  Build 不联网
                    └───────────────┬──────────────────────────────┘
                    ┌───────────────▼──────────────────────────────┐
   L5  生成         │ internal/gen   IR → Driver → Emitter → Sink  │  纯内存，单落盘点
                    └───────────────┬──────────────────────────────┘
                    ┌───────────────▼──────────────────────────────┐
   L4  交互         │ pkg/interaction  Context / Pipeline / Egress │
                    │                  Scheduler / Hook            │
                    └───────────────┬──────────────────────────────┘
                    ┌───────────────▼──────────────────────────────┐
   L3  会话         │ pkg/session   连接 / 绑定 / 配对 / 有序关闭  │  不反序列化
                    └───────────────┬──────────────────────────────┘
                    ┌───────────────▼──────────────────────────────┐
   L2  分帧         │ pkg/frame     帧体 → cmd / seq / 载荷       │  不 import protobuf
                    └───────────────┬──────────────────────────────┘
                    ┌───────────────▼──────────────────────────────┐
   L1  传输         │ pkg/net       TCP / UDP / 内存传输           │  不认识命令号
                    └──────────────────────────────────────────────┘

  可选基础设施（与通信栈平行，双向零耦合）
  ┌──────────────┐  ┌──────────────┐
  │ pkg/cache    │  │ pkg/db      │   分片 KV / SQLite
  └──────────────┘  └──────────────┘
```

`archtest` 用 `go list -deps` 断言：只能向上依赖，`pkg/frame` 与 `pkg/session`
禁止 import protobuf，可选基础设施不得反向依赖通信核心。

## 二、契约（唯一事实来源）

```toml
name use listen dial reconnect timeout proto codec cache db route   # 顶层
from req resp req_cmd resp_cmd bind bind_method group public kind interval interval_from  # [[route]]
name interval                                                                                # [[task]]
```

| 键 | 作用 | 备注 |
|---|---|---|
`listen` / `dial` | 决定角色与地址 | `tcp://` 或 `udp://`，二者只写一个 |
`use` | 复用纯契约 `.spec.toml` | 只支持 1 层 |
`codec` | 线格式 | `cmd16` / `cmd32` / `envelope` 或 `[codec] type=... msg=...` |
`[cache]` | 服务级缓存参数 | `enabled/shards/ttl/max_entries` |
`[db]` | 服务级数据库 | `enabled/dsn/log_sql/slow_threshold/busy_timeout/max_read_conns` |
`bind` | 身份字段（key） | 仅 string；值取运行时 `ClientID`，生成 `ToXxx()` |
`bind_method` | 覆盖身份方法名 | 连写字段用（`devicemac` → `ToDeviceMac`） |
`group` | 业务分组 | 落 `handler/<group>/<msg>.go`；不写则平铺 |
`public` | 暴露给其他服务 | 生成 `api.go`，经 `p.<Svc>` 调用 |
`kind` | 处理器形态 | `handle` / `notify` / `once` / `periodic`，不写按方向推导 |
`interval` / `interval_from` | 周期 | 默认间隔 / 应答里可改周期的字段（秒） |
`[[task]]` | 本地周期任务 | `name` + `interval`，不绑报文 |

旧写法 `[route.trigger]` 仍兼容：`interval` → `periodic`，`login_after` → `once`。

严格解析：未知键、递归 `use`、端口冲突、重复命令号、模型与属性不匹配，
全部在 `prism gen/check` 阶段报错并给 Hint。

## 三、五种处理器形态

形态由「方向」×「kind」决定；所有业务方法的第一个参数都是标准 `context.Context`，
依赖统一挂在 `Handler` 上（`h.Session` / `h.Cache` / `h.DB` / `h.SetTimer`）。

| 形态 | 何时产生 | 业务方法 | 谁驱动 |
|---|---|---|---|
| `handle` | 对端发起 + `resp` | `(ctx, req) (*pb.Ans, error)` | 入站报文 |
| `notify` | 对端发起 + 无 `resp` | `(ctx, req) error` | 入站报文 |
| `once` | 本端发起 + `kind=once` | `(ctx) error` | 连接建立后一次 |
| `periodic` | 本端发起 + `kind=periodic` | `(ctx) error` + `Timer(task)` | 调度器 |
| 本地任务 | `[[task]]` | `(ctx) error` + `Timer(task)` | 调度器 |

`Timer(task)` 给默认周期，`ctx.SetTimer(task, d)` 运行期覆盖；
周期任务在一次性任务（登录）成功后才开始计时。

## 四、线格式与传输

| 线格式 | 帧结构 | seq 位置 | 并发 |
|---|---|---|---|
`cmd16` | `[1B cmd][proto]` | 无槽位 | 单命令单在途 |
`cmd32` | `[2B cmd][4B seq][proto]` | 帧头 | 多路复用 |
`envelope` | `Packet + oneof` | 信封 `seq` | 多路复用，cmd = 分支字段号 |

| 传输 | 组帧 | 特点 |
|---|---|---|
`tcp://` | 长度前缀 | 真连接，断线重连 |
`udp://` | 一报文一帧（不加长度前缀） | 无连接，受 MTU 限制 |

## 五、生成物

| 路径 | 内容 | 策略 |
|---|---|---|
`gen/pb/<group>/<group>.pb.go` | 消息代码 | protoc |
`gen/pb/<group>/prism_pb.go` | 命令号常量 | 覆盖 |
`gen/p/` | `p.Log` + 跨服务门面 `p.<Service>` | 覆盖 |
`gen/boot/boot.go` | 拉起全部服务 | 覆盖 |
`gen/boot/<svc>/codec.go` | 命令表 + 配对 + 消息工厂 | 覆盖 |
`gen/boot/<svc>/bind.go` | 身份提取 | 覆盖 |
`gen/boot/<svc>/run.go` | 装配：Config / 任务表 / 启停 | 覆盖 |
`services/<svc>/handler/session.go` | `Session.Send` / `SendNoReply` | 覆盖 |
`services/<svc>/handler/z_handler.go` | 统一注册表 `Handlers()` | 覆盖 |
`services/<svc>/handler/<msg>.go` | 业务方法（一报文一文件，`group/` 归组） | 首次生成
`services/<svc>/handler/on_*.go` | 生命周期钩子（一函数一文件） | 首次生成
`services/<svc>/handler/internal/` | 自起子服务：sender.go + example/ | 首次生成 |
`services/<svc>/store/store.go` | cache / db 封装 | 首次生成 |
`services/<svc>/api.go` | 对外契约 | 首次生成 |

## 六、运行时能力

| 能力 | 入口 |
|---|---|
单发 / 请求应答 | `Egress.Send` / `Egress.Call` |
定向发送 | `handler.To(id)`（由 `Runtime.PeerConn` 注入） |
可替换查找 | `handler.SetLookup(fn)` |
周期任务 | `Scheduler`（ticker 驱动，`SetInterval` / `SetEnabled` / 暂停恢复） |
报文观测 | `Runtime.Subscribe(hook)`（返回取消函数）/ `ToObserve()` 的 `/api/events` |
身份设置 | `Runtime.SetClientID` / `Runtime.ClientID` |
会话作废 | `Runtime.Invalidate`（重连后按序补报） |
缓存 / 数据库 | `pkg/cache`、`pkg/db`，由 `store` 装配 |

## 七、CLI

```bash
prism init [dir] [-m module]   初始化（本地构建会写 replace，开箱即跑）
prism gen                      生成 gen/，补 services/ 骨架
prism check                    契约校验 + 领域隔离红线
prism tree                     目录视图：分组 / 服务 / 文件归属
prism doctor [-install]        工具链自检与安装
prism doc web [-addr]          离线文档
prism version
```

## 八、边界（刻意不做）

| 不做 | 原因 / 替代 |
|---|---|
框架内建面板 | 观测走 `Subscribe` + 只读 HTTP，UI 由外部实现 |
缓存 / 限流策略 | 只提供装载能力，策略属于业务 |
MQTT | broker 语义与 `Listen/Dial` 不兼容，建议外部网关 |
时间轮 | 每任务一个 ticker；任务数 < 20 时更简单也更快 |
QoS 去重 | UDP/MQTT 重复投递需业务幂等 |

## 九、已知限制

- 一个服务只能选一个 `codec`（不能按路由选线格式）
- `use` 只支持 1 层继承
- `cmd16` 无关联号槽位：同一命令单在途，并发要用 `cmd32` / `envelope`
- `store/store.go` 首次生成；改契约 `[cache]` 参数后需手动同步 `New()`
- 登录 handler 内 `ctx.To(id)` 不可用（绑定发生在 handler 返回之后），立即回包用 `ctx.Conn`
- UDP 下单帧受 MTU 限制，大报文需业务分片
