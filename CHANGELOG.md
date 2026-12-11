# 更新日志

本项目遵循 [语义化版本](https://semver.org/lang/zh-CN/)。
模块路径 `github.com/lucas-sw/prism`，托管于 GitHub。

## [Unreleased]

### CLI：生成命令仍用 `prism gen`

- 生成器包内部路径保持 `internal/generate`；
- CLI 只暴露 `prism gen`，不再提供 `prism generate`；
- init 输出固定为两步：`cd <dir> && prism gen`、`go mod tidy && go run .`。

### 历史：生成器包 `gen` → `generate`

- CLI 子命令 `gen` 改为 `generate`；
- 生成器包 `internal/gen` 改为 `internal/generate`；
- 入口文件 `cmd/prism/genv1.go` 改为 `generatev1.go`；
- 生成目录统一为 `app/`（消息 / 门面 / boot），不再使用旧 `gen/` 目录；
- 文档、archtest、Makefile 同步更新。

### BREAKING：清理旧 fileproxy 命名，统一到 httpproxy

- TOML 契约段 `[fileproxy]` 更名为 `[httpproxy]`；
- 生成目录 `services/<svc>/fileproxy/` 更名为 `services/<svc>/httpproxy/`；
- 生成访问器改为 `httpproxy.Proxy()` / `httpproxy.URL(key)`，下载路径统一为 `/f/<key>`；
- 删除 `pkg/httpproxy.LegacyConfig` 与 `compat.go`，生成器直接装配 `Config`；
- 旧字段 `oss_sign` / `oss_region` / `max_concurrent` / `download_timeout` / `oss_tls_*`
  不再生成；OSS 配 AK/SK 走 `oss` 驱动，不配走 `url` 驱动。

### 生成器：修复 `Modify` 多字段更新的参数错位

- `services/<svc>/db` 模型的 `Modify(map[string]any)` 之前按 map 迭代顺序
  收集列与参数，却只对列名排序，导致多字段更新时值与列错位
  （如字符串写进 `is_done` 整型列）。
- 现在先收集并排序列名，再按同一顺序生成 `sets` / `args`。
- 已生成的模型文件是 `CreateIfMissing`，升级后需删除旧文件再执行 `prism gen`。

### httpproxy：重写文件代理（替代 pkg/fileproxy）

- 新引擎：worker 边下边传（`.part`），客户端可实时读取；同 key 单飞
- 多驱动：`oss` / `cos` / `obs` / `kodo` / `s3` / `url` / `file`（U 盘）
- 客户端侧纯 HTTP；TLS 只用于 worker → 上游
- 内置 `/proxy?url=` 网页下载代理（默认拒绝内网地址）、`/files` + `/api/files`
  文件列表、`POST /api/upload` 上传（token 鉴权）
- `/status` 暴露 Requests / Fetches / Failed / BytesSent 与缓存体积
- 旧 `pkg/fileproxy` 的 USB/签名等能力由新驱动取代

### 生成器：工具拆包 + 泛型缓存

- `services/<svc>/infra/` 拆为 `cache/` + `fileproxy/` + `db/`
- `cache/cache.go` 生成单例与泛型 API：`Set/Get/GetOrSet/Delete/Has`，
  支持 `WithTTL` / `WithCodec`（Auto：proto.Message 走 proto，其余 JSON）
- `cache/key.go` / `cache/cmodel.go` 首次生成，归业务：键、类型、TTL
- `db/db.go` 与表模型同包，模型直接调 `DB()`

### 会话：空闲租约与失败统一

- 契约新增 `lease`：超过该时长没有入站帧即判定离线
- 服务端：注册表剔除 + `OnOffline` + `OnOfflineReason(reason)`
- 客户端：自动重连并重新登录（未配 reconnect 时以 lease 为间隔）
- `Peer.Fail(reason, err)`：读失败 / 写失败 / 租约到期统一关闭连接，
  首因留存、关闭幂等（对齐 net/http persistConn）
- 测试矩阵：服务端租约下线、客户端租约重登、心跳续约不误杀、写失败关闭


### BREAKING：重划 L1–L4 分层，移除信封（envelope）编解码

- 新增 **L2 `pkg/wire`**：`Frame` / `Codec` / `CodecFactory` 与内置 `LenCmdCodec`
  （`cmd16` / `cmd32` 即它的两个预设）。分帧、魔数、长度、CRC、加解密
  全部收口到 `Codec`，`session.Peer` 只认 `wire.Frame`。
- **删除信封双轨**：`pkg/session` 的 `envelope.go` / `header.go` / `wirecodec.go`、
  `interaction.EnvelopeMeta`、`pkg/frame` 整体移除；契约 `codec = "envelope"`
  与 `[codec] file` 的信封语义不再支持。
- **L1 抹平 TCP/UDP**：`pkg/net.FrameIO` 提供「一帧的读写作用域」——
  TCP 用缓冲流，UDP 一次读整包再交给 L2；同时修掉 UDP 读缓冲不足时的静默截断。
- **关联号语义收紧**：`wire.Frame.Seq` 是字符串，空串表示线格式没有关联号槽位，
  与「关联号为 0」「解析失败」区分开，不再折叠。
- **按连接状态**：`CodecFactory` 每连接创建实例，`Peer.Codec()` 交给 L4，
  密钥协商后可直接更新（CISS 用例即此路径）。
- 生成器：`cmd16` / `cmd32` 装配 `wire.Cmd16` / `wire.Cmd32`；
  `[codec] type = "custom"` 的业务文件改为实现 `WireCodec() wire.CodecFactory`，
  生成的 `New` 直接采用。
- 验收：DCPS（TCP + 魔数 + CRC32）与 CISS（UDP + AES-ECB + 动态密钥）两个
  真实协议端到端通过。


### 生成器：`codec = "custom"` 支持自定义帧格式

协议自带帧头（魔数、长度字段、CRC、加密标志）时，不再需要改生成物：
契约写 `[codec] type = "custom"` + `file`，业务文件实现
`FrameWirer() pnet.Wirer` 与 `FrameCodec(p *session.Peer) session.WireCodec`，
生成器把它注入 `Blueprint` 并把 Framer 固定为 `WholeBodyFramer`。

- 新增 `session.Peer.SetWireCodec` 与 `Blueprint.WireCodec`：按连接注入线格式，
  可基于对端身份绑定密钥等连接级状态；
- 首次生成铺一份可编译的骨架（魔数 + 长度 + 命令号 + 载荷 + CRC32，即 DCPS 布局），
  业务改骨架即可，`prism gen` 不覆盖；
- `assembly` 允许 `framing = "custom"`（外壳由 Blueprint 显式提供）；
- 新增集成测试：生成 → 编译 → 真实 TCP 上跑通登录与周期心跳。


### 生成器：服务可持有句柄（Service Handle）

`app/boot/<svc>/run.go` 不再只有 `Run`，而是同时生成可持有的句柄，
**对外只有 `Run` 与 `Stop` 两个方法**：

```go
svc, err := boot.New(logger)   // 只装配，不监听
go svc.Run(ctx)                // 唯一的网络副作用入口，阻塞运行
_ = svc.Stop(ctx)              // 幂等停止，随后 Run 返回 nil
ans, err := svc.API.Notify(ctx, req)  // 有 public 路由时可用
```

- 新增生成：`Service` 句柄（`Runtime` / `Handler` / `API` 字段）、
  `New`、`(*Service).Run`、`(*Service).Stop`；
- 包级 `Run(ctx, logger)` 改为 `New` + `svc.Run`，日志与错误前缀不变，
  `launcher` / `main.go` / `facade.<Service>` 无需改动；
- `New` 不产生本服务的 Listen/Dial；例外是契约启用 `[fileproxy]` 时
  其 HTTP 监听仍在装配阶段启动（既有行为）；
- `Stop` 幂等，重复调用返回同一结果，并清理包级 `Runtime` 与门面；
- 新增测试：生成器结构断言 + 生成工程内真实 `New/Run/Stop` 集成用例。

## 生成器：依赖挂在 handler 上，业务方法只吃 context.Context

契约新增 `kind`（`handle` / `notify` / `once` / `periodic`）、`interval`、
`interval_from`，以及不绑报文的 `[[task]]`。`prism gen` 据此生成五种形态：

- `handle`：`(ctx context.Context, req) (*pb.Ans, error)`
- `notify`：`(ctx context.Context, req) error`
- `once`：`(ctx context.Context) error`，连接建立后调用一次
- `periodic`：`(ctx context.Context) error` + `Timer(task) time.Duration`
- `[[task]]`：本地周期任务，同样由 `Timer(task)` 给默认周期

依赖统一挂在 `Handler` 上，去掉中间的 reqctx 包：

- `h.Session.Send(ctx, cmd, req, ans)` / `SendNoReply(ctx, cmd, req)`；
  服务端首参为 `clientID`；
- `h.Cache` / `h.DB`：只在契约启用时存在；
- `h.SetTimer(task, d)`：运行期改周期，`d <= 0` 恢复 `Timer` 默认值；
- `interval_from` 在每次应答后自动回写调度器。

删除装配器向业务的反向注入与全部生命周期钩子：`Handler.Store`、`To`/`Lookup`、
`SetTo`/`SetLookup`、`NewWith(rt)`、`wire.go`、`on_*` 五个钩子、`handler/internal`、
`reqctx` 包；移除 `interaction.FuncTask` / `TaskSpec` / `NewTasks`。

生成物调整：新增 `handler/z_tasks.go`（任务名常量 + `Once()` / `Tasks()`）、
`handler/timer.go`（默认周期，首次生成后归业务）、`handler/session.go`（出站会话）。

修复：

- 扫描 TOML 同目录的 `*.sql`，生成 `services/<svc>/model/`：每个表一个 struct，
  方法为 `Create()` / `Get()` / `Modify(map)` / `Remove()` 与 `Query<Type>().Where().Find()`；
  不引入 gorm，底层是 `pkg/db`（新增 `Query` 构造器、`WithContext`/`FromContext`）；
  建表 DDL 由 MySQL 结构转写成 SQLite，落在 `model/migrations` 包内；
- `store` 改为进程内单例：装配层 `store.Init(Config{DSN, Cache, Migrate})`，
  业务任意位置 `store.Store().Cache()` / `store.Store().DB()`；未 Init 取用即 panic；
- `handler` 去掉 `Cache` / `DB` 字段；`[db]` 不再注入 handler；
- 手写 `api.go` 的门面按实际 `NewAPI` 签名注入，不再盲传 `nil`；
- 新增 `[fileproxy]`：文件代理随服务启动，支持 OSS 回源（AK/SK 签名 v1/v4）、
  U 盘直读、本地缓存（默认 `/tools/repos`）、`self_addr` 自访问地址；
  TLS 与 AK/SK 全部从配置变量读取，不落 certs 目录；
- 目录/包名重新梳理：
  - 生成目录 `gen/` → `app/`：`gen/p → app/service`（门面）、`gen/pb → app/pb`、`gen/boot → app/boot`；
  - 框架包 `pkg/app` → `pkg/launcher`（它只做启动顺序编排，不再与生成目录 `app/` 撞名）；
  - 旧 `gen/` 目录在 gen 时自动删除；
- `Handler` 去掉 `Cache` / `DB` 字段：缓存与数据统一走 `store.Store()`；
- 生成物统一加 `z_` 前缀，让「不该改的文件」在目录里一眼可辨：
  `session.go → z_session.go`、`timer.go → z_timer.go`（包名仍是 handler）；
  升级时自动清理旧名字的生成物（只删带 DO NOT EDIT 头、且未被手改的）；
- 门面扫描优先用本次生成的 api.go：有 public 路由时不会再出现 `p` 里 `var ()`；
- 新增 `kind = "emit"`：只生成发送方法，框架不注册任何调度，由业务按需推送
  （如 OTA 进度上报）；`emit` 可以加 `public = true`，把发送能力暴露到 `api.go`；
- SQL 解析支持 SQLite 风格的 `--` 行注释（含行尾注释）、列内联 `PRIMARY KEY`、
  表级 `CHECK` 约束忽略不计；主键在 struct tag 标为 `primary_key:"true"`；
- `store/store.go` 改为每次覆盖（纯生成物），升级后不会再出现
  `undefined: store.Init` 这种新旧产物混用；
- 删除 `[[route]] group` 关键字：它生成的是子包里的另一个 `Service` 类型，
  而非同一个 `Handler`，抽象有误；现在所有业务方法平铺在 `handler/<msg>.go`；
- `bind` 支持整数标量（如 `uint32 terminalId`）：运行时 ClientID 是十进制字符串；
- 新增 `[codec] file = "..."`：信封编解码器可由业务接管（字段填充、请求/响应判定）；
- 入站 `ctx` 的生命周期绑定到连接：断线或 `Shutdown` 时 `ctx.Done()` 关闭，
  OTA 这类长任务可直接感知；
- `Handler.New` 构造的 `Session` 未回指 handler，`h.Session.Send` 必定空指针；
  补回归测试 `TestSessionSelfReference`；
- envelope / codec 生成物里的 `%%02X` 转义缺陷，会让 `go vet` 报错；
- 生成物不再设成只读 `0444`，`prism gen` 重复执行与 IDE 格式化不再被拒；
- 客户端首次登录失败时，有 `reconnect` 就交给重连循环退避重登，没有则直接失败退出。


### 生成器：业务层按处理器形态生成，资源只走 reqctx

契约新增 `kind`（`handle` / `notify` / `once` / `periodic`）、`interval`、
`interval_from`，以及不绑报文的 `[[task]]`。`prism gen` 据此生成五种业务形态：

- `handle`：`(ctx, req) (*pb.Ans, error)`
- `notify`：`(ctx, req) error`
- `once`：`(ctx) error`，连接建立后调用一次
- `periodic`：`(ctx) error` + `Timer(task) time.Duration`
- `[[task]]`：本地周期任务，同样由 `Timer(task)` 给默认周期

业务侧只认 `*reqctx.ReqCtx`：

- `Deps` 承载 `Egress` / `Conn` / `Clients` / `Cache` / `DB`，由 `gen/boot` 装配；
- `Session.Send(cmd, req, ans)` / `SendNoReply(cmd, req)`；服务端首参为 `clientID`；
- `ReqCtx` 同时实现 `context.Context`，`ctx.Done()`/`ctx.Err()` 可直接用；
- `ctx.SetTimer(task, d)` 运行期改周期，`d <= 0` 恢复 `Timer` 默认值。

删除装配器向业务的反向注入与全部生命周期钩子：

- 移除 `Handler.Store`、`To`/`Lookup`、`SetTo`/`SetLookup`、`NewWith(rt)`、`wire.go`；
- 移除 `on_start` / `on_stop` / `on_login` / `on_offline` / `on_reply` 五个钩子；
- 移除 `handler/internal/` 自起子服务骨架（长任务直接在方法里用 `ctx` 起 goroutine）；
- `gen/boot` 不再把 `Outbound` 注入 `OnLogin`，登录只是一次性任务。

生成物调整：新增 `handler/z_tasks.go`（任务名常量 + `Once()` / `Tasks()`）与
`handler/timer.go`（默认周期，首次生成后归业务）；`handler.go` 只保留
`Handler` 结构体与 `New(Deps)`。


### pkg：并发与网络缺陷修复

- `interaction.Scheduler`：每轮 Start..Stop 使用独立 runState（ctx + WaitGroup）；`Stop` 取消 ctx，阻塞在 `c.Ctx().Done()` 的任务可立即退出；并发 `Start`/`Stop` 不再 WaitGroup 撞车
- `net.UDP`：改为单读循环 + 按对端分发表，修复多客户端串包与「每个包都被当成新连接」；每连接独立接收队列（满则丢弃，不阻塞主循环）；`Close` 联动关闭全部子连接
- `session.Server`：`Peer.Close` 时同步从注册表摘除，去掉每条连接一个等 `Done` 的 goroutine；新增 `Server.Close`（停止监听 + 关连接）
- `interaction.Pipeline`：中间件洋葱链在构造期一次性装配，消除每帧闭包分配

### pkg/assembly：并发修复与目录收敛（破坏性）

- 修复 `frameFeed` 数据竞争：订阅表改为 copy-on-write，读路径取快照遍历、写路径换新切片，不再原地改数组
- 订阅者改用自增 id 标识：不再对 `interaction.Hook` 做 `==` 比较，含 map/func 字段的实现不会 panic
- `Runtime.Subscribe(hook)` 改为返回取消函数 `func()`（幂等）；删除 `Runtime.Unsubscribe`
- 删除 V0 遗留：`assembly.Load` / `assembly.Parse`（运行时不再读 prism.toml）、`CacheConfig` / `DBConfig`
- 删除未被使用的 `NewLogger` / `LogOptions` / `NewHook` / `Steps`；默认日志收敛为 `newDefaultLogger`（JSON → stdout）
- 删除未使用的 `ServiceConfig.Reconnect`（字符串形态），只保留 `ReconnectEvery`；旧工程的 `gen/` 需重新生成
- 文件收敛：源码 9 → 3（config / bootstrap / observe），测试 10 → 3；删除死目录 `cmd/prism/templates/`（12 个文件）

### 启动编排：pkg/app

- 新增 `pkg/app`：服务注册表 + 顺序拉起；生成物只负责 `RegisterAll()`
- 默认顺序：server 先、client 后，同角色按服务名；server 监听成功（`assembly.OnListen`）后才拉起下一个
- 新增契约键 `order = N`：显式覆盖默认顺序（越小越先）
- 选择性启动：`go run . -services=a,b` 或 `PRISM_SERVICES=a,b`；未知服务名报错并列出可用服务
- `pkg/app.FailFast(false)` 可让单个服务失败不拖垮整体

### 破坏性变更：契约简化

- 删除路由键 `name`：方法名固定为 `req` 去掉 `Req` 后缀（`CheckOTAReq` → `CheckOTA`），与报文 1:1
- 删除路由键 `handler`，统一为 `group`：方法落 `handler/<group>/<msg>.go`；不写则平铺
- 删除路由级 `interval`，改为 `[route.trigger]` 子表：
  `login_after`（登录后延迟首包）+ `interval`（周期），两者可叠加；删除 `delay`
- `trigger` 只能挂在发起端；接收端声明直接报错
- 新增路由键 `public`：生成 `api.go`，其他服务经 `p.<Svc>` 调用；只能标在接收端

### 生成物：一函数一文件

```
services/<svc>/
├── api.go                    public 路由生成（否则手写）
├── reqctx/reqctx.go          生成，覆盖
├── store/store.go            首次生成
└── handler/
    ├── handler.go            结构体 + New + Outbound（首次生成）
    ├── z_handler.go          注册表（覆盖）
    ├── wire.go               NewWith 接缝
    ├── on_start.go … on_reply.go   生命周期钩子，一函数一文件
    ├── login.go              未分组报文：方法在 Handler 上
    ├── <group>/<msg>.go      分组报文：子包 Service
    └── internal/             自起子服务（sender.go + example/ + .gitkeep）
```

`lifecycle.go` 取消；方法名与文件名均由报文名推导。

### 运行时

- `OnLogin(ctx, clientID, out)` 统一两端钩子，每次登录/重连各一次
- `out` 按角色分化：客户端是 `interaction.Sender`，服务端是 `interaction.Router`（`To` / `Broadcast`）
  ——服务端此前注入的 `rt.Sender()` 恒返 `ErrOffline`
- 客户端不再把「连接建立」当「登录成功」：有登录路由时在收到 `LoginAns` 后
  `Resume` + `OnLogin`，`login_after` 从此刻计时
- 服务端每台设备登录不再重置全局调度计时（`Resume` 只在仍暂停时调用一次）

### 可持久化任务

- `pkg/interaction`：`Job` / `JobStore` / `JobHandler` / `JobRunner.TryResume`
- `pkg/jobs`：文件实现（`.tmp + rename`，补 fsync 与目录同步；损坏文件计数）
- 框架在「启动完成」与「登录成功」各扫一次；`ErrResumeInFlight` 不再静默丢弃

### 校验

- 同一协议分组混用不同 `codec` 时生成期报错（否则命令号常量互相覆盖）
- `gen/p` 支持多协议分组（门面按服务所属分组起 pb 别名）
- `bind` 指向不存在/非 string 字段时生成期报错
- `archtest` 新增 `pkg/jobs` 双向隔离红线

## [v0.2.2] - 2026-12-08

装配层解耦：出站能力不再是「先 Build 再打补丁」。

### 新增

- `assembly.Blueprint.Setup func(rt *Runtime) (map[uint32]interaction.Handler, error)`：
  在运行时核心就绪、尚未收包时回调，业务可在构造 handler 时直接注入出站能力。
  与 `Handlers` 互斥，同时设置立即报错。
- `Runtime.OnClose(func() error)`：注册关闭钩子，`Shutdown` 时逆序执行且只执行一次；
  `Setup` 失败时也会执行，用于回收已分配资源。
- `Runtime.Sender()`：与连接绑定的出站发送器（`Send`/`Call`），
  业务模块不必再持有 `Conn` 或 `Runtime`。
- 生成物新增 `services/<svc>/handler/wire.go`（首次生成后归业务维护）：
  `NewWith(rt)` 是构造期注入的接缝，替代 `SetNotify` 之类的事后补丁。

### 变更

- `gen/boot/<svc>/run.go` 改用 `bp.Setup`：`handler.New()` 在 `Build` 内部、
  运行时就绪后调用；服务端 `SetTo` 与 `[db]` 的 `Store.Open` 一并移入 Setup，
  `Store.Close` 走 `OnClose`。
- `Handler.Handlers()` 现在总是生成（无入站路由时返回空表），
  让 Setup 的返回形态对所有服务一致。

## [v0.2.4] - 2026-12-08

CLI 版本号不再写死。

### 修复

- `prism version` 在 `go install ...@vX` 场景下从构建信息读取真实版本，
  不再回退到写死的 `0.2.1`；本地 `go build` 显示 `dev` 或 `vX+dirty`。
- `prism init` 的兜底依赖版本随之更新到 `v0.2.4`。

## [v0.2.3] - 2026-12-08

把 `Handler` 结构体从「每次覆盖」的生成物里挪出来，让业务字段能长期存活。

### 变更

- 新增 `services/<svc>/handler/handler.go`（首次生成后归业务维护）：
  承载 `Handler` 结构体、`New()`、`SetTo`/`SetLookup`/`lookup`。
  业务想加自己的字段（引擎、队列、通知器）直接加在这里，`prism gen` 不再抹掉。
- `z_handler.go` 只保留随路由变化的 `Handlers()` 注册表（仍每次覆盖）。
- `docs/USAGE.md` 增加「出站：构造期注入（Setup）」一节。

## [v0.2.1] - 2026-12-08

修复 `prism init` 生成的 go.mod 版本号，解决下游服务拉不到依赖的问题。

### 修复

- **发布版写真实 tag**：`goModV1` 不再把 `v0.0.0` 当成可分发版本。`v0.0.0` 是
  本地 `replace` 的占位版本，从未发布过，别的机器 `go mod tidy` 会直接报
  `reading github.com/lucas-sw/prism/go.mod at revision v0.0.0: unknown revision`。
  现在发布版写 `depVersion`（`make cli` 用最近的 tag 注入，缺省 v0.2.1）。
- **去掉过期硬编码**：原先固定写 `v0.1.1`，已落后于 v0.2.0。
- **本地构建分支加注释**：生成的 go.mod 里明确标注 `replace` 只在本机有效，
  换机器/进 CI 要删掉它并改成真实版本。
- **版本回退值**：`prism version` 的兜底值由 `0.0.5` 更正为 `0.2.1`
  （`go install` 等不传 ldflags 的场景会用到）。

## [v0.2.0] - 2026-12-08

V1 架构重写：从「模板渲染 + 目录约定」改为**编译器式管线**，并把契约收敛成
一个 TOML = 一个服务。

### 架构

- 生成链路：`IR → CodecDriver → Emitter（纯内存）→ Artifact → Sink（唯一落盘点）`
- 目录定型：`proto/<group>/`（手写契约）→ `gen/`（生成）→ `services/<svc>/`（手写）
- 报文按分组装配：一个 `.proto` 一个包 `gen/pb/<group>/`，同名消息跨组不冲突
- 跨服务只经 `gen/p`：`services/A` 禁止 import `services/B`，`prism check` 强制

### 服务四层

```
services/<svc>/
├── api.go                 对外契约（p.<Service> 的实现方）
├── reqctx/reqctx.go       请求上下文：interaction.Context + Store + To + 身份方法
├── store/store.go         服务独占的 cache / db
└── handler/
    ├── z_handler.go       统一注册表（每次覆盖）
    ├── lifecycle.go       OnStart/OnStop/OnOnline/OnOffline/OnReply
    └── <file>.go          业务方法，按契约 handler 键拆分
```

### 契约

- 顶层键：`name use listen dial reconnect timeout proto codec cache db route`
- 路由键：`from req resp req_cmd resp_cmd name bind bind_method interval handler`
- `[cache]` / `[db]` 服务级装配：`pkg/cache`、`pkg/db` 真实生效，未启用则不生成代码
- `bind` 只声明身份字段，取值来自运行时 `ClientID`（`SetClientID` 可改）

### 业务模型

四种模型由「谁发起 × 要不要回」决定，与 `interval` 正交：
`send-recv` / `send-only` / `recv-send` / `recv-only`。
一个服务可挂任意多条 `interval`，各自独立计时。

### 传输与线格式

- 传输：`tcp://` / `udp://`，业务无感
- 线格式：`cmd16` / `cmd32` / `envelope(Packet+oneof)`
- `seq` 归还传输层：连接分配关联号，业务不可见（`cmd16` 无槽位，单命令单在途）

### CLI

`prism init` / `gen` / `check` / `tree` / `doctor` / `doc` / `version`。
本地构建的 CLI 会在 `init` 时直接写 `replace`，三步即可跑通。

### 移除

- 旧布局 `apps/<app>/`、`contracts/`、`configs/`、`templates/*.tmpl`
- 反射式错误应答（`fillErrorFields`）
- `example/` 目录（框架稳定前不再维护示例）

## [v0.1.0-opss.2] - 2026-12-07

针对 OPSS 改造申请（基线 ee0bed1）的框架侧支持。

### 新增

**`[transport]` 传输外壳** —— 支持自带魔数/尾标记/整帧消息的协议：

| 键 | 取值 | 说明 |
| --- | --- | --- |
| `kind` | `tcp` / `udp` | UDP 为一报文一帧 |
| `magic` / `tail` | 字节数组 | 首尾固定标记，不匹配丢弃 |
| `strip` | 布尔 | 交付前剥离标记 |
| `cmd_in_protobuf` | 布尔 | 整帧即消息，命令号由 `[envelope]` 解析 |

生成 `apps/<app>/transport_gen.go`，暴露 `Transport()` / `Wirer()` / `Framer()`。

**UDP 传输** `pkg/net`：

- `pnet.UDP`：`Listen`/`Dial`，`Accept` 绑定单对端，`Read` 只接受已绑定来源
- `pnet.DatagramWirer`：一次读写即一报文，支持首尾魔数校验与剥离
- `pframe.WholeBodyFramer`：整帧即消息（命令号不在首字节）

**会话生命周期**：

- `Runtime.Invalidate(ctx)`：主动作废会话，保留重连循环
- `Runtime.SetClientID(id)`：运行期变更本端身份，下次拨号生效
- `Blueprint.LoginKeyFrame func(session.Frame) string`：身份来自信封而非业务消息

**信封增强**：

- `Header.ReqIDStr`：字符串关联号（如 DCPS 的 `requestId`）
- `Frame.Envelope`：携带原始信封，回复时原样交回 codec
- `interaction.EnvelopeMetaProvider`：codec 向业务透传终端地址/状态码
- `[envelope.fields].cmd` 接受 enum 与全部整型
- `[envelope.fields].code` 改为可选

### 修复

- **重连后 `OnOnline` 缺失、断连时 `OnOffline` 永不触发**：
  `reconnectLoop` 的断连分支补调 `onDisconnect`，重连成功补调 `onLogin`
- enum 命令号缺少类型转换，导致生成代码无法编译
- `prism proxy` 在只读配置目录下只报裸错误：现在给出 `XDG_CONFIG_HOME` 提示

### 文档

- USAGE：`[transport]` 章节；`group` 规则更正（已无白名单，仅要求合法 Go 包名）；
  周期任务注册时机与 `SetInterval` 覆盖优先语义；主动作废会话与身份热重载流程

## [v0.0.5] - 2026-12-07

### 新增

**`[[envelope.binary_header]]` —— TOML 描述二进制头**

解决非 protobuf 报文头（魔数 + 定长字段 + CRC）无法配置的问题。
逐字段声明字节布局，`prism gen` 生成零反射、不依赖 protobuf 的头编解码器。

```toml
[envelope]
endian = "be"
resp_cmd_mask = 0x80

[[envelope.binary_header]]
field = "magic"
type  = "u16"
value = 0xBEEF

[[envelope.binary_header]]
field = "cmd"
type  = "u16"

[[envelope.binary_header]]
field = "crc"
type  = "u16"
algorithm = "crc16-modbus"
covers    = "payload"
```

- `field`：magic / cmd / req_id / is_resp / src_term_id / dst_term_id / code / length / crc / reserved
- `type`：u8 / u16 / u32 / u64 / i32 / bytes（bytes 需 `size`）
- 校验算法：crc16-modbus / crc16-ccitt / crc32-ieee / sum8
- `endian`：be（默认）/ le
- `covers`：full（默认，含头）/ payload

生成期校验：cmd 必需、type 合法、CRC 宽度与算法匹配、magic 值不超宽、
binary_header 与 message 互斥。

### 修复

- `[envelope]` 白名单遗漏 `payload_kind`，直接以 route TOML 调用生成器时报未知键
- `pickEnvelope` 只识别 `message`，导致只配 `binary_header` 时不生效

## [v0.0.4] - 2026-12-07

### 新增

**信封（Envelope）适配层** —— 让 L2/L3 统一处理业务协议自带的报文头，
同时保持核心与具体协议完全解耦。

- `pkg/session`：新增 `Envelope`、`EnvelopeCodec` 接口、
  `DefaultHeaderCodec`（21 字节定长头）与 `ValidateEnvelopeCodec`
- `pkg/interaction`：新增 `EnvelopeMeta`、`WithEnvelopeMeta`、
  `EnvelopeMetaFrom`、`Context.Meta()`，业务层无需引用信封类型即可读到
  命令号/关联号/终端 ID
- TOML 新增可选 `[envelope]` 段（`message` / `resp_cmd_mask` / `[envelope.fields]`）
- `prism gen` 生成 `apps/<app>/envelope_gen.go`：零反射读写 `pb.Packet`
- 生成期校验：消息存在、字段名正确、字段类型兼容、不允许半配置

### 兼容性

- 未配置 `[envelope]` 时行为与之前完全一致（写入说明性常量 `envelopeConfigured = false`）
- 既有 `Frame` / `Egress` / 生成器主链路未改动

## [v0.0.3] - 2026-12-07

### 修复

- **`prism doc web` 的 `/raw/` 路由 Content-Type 错误**：此前一律返回
  `text/markdown`，导致浏览器把 `architecture.svg` 当纯文本显示。
  现在按扩展名给出：`.svg` → `image/svg+xml`、`.md` → `text/markdown`。
- `docs/docdata.go` 的 `go:embed` 加入 `*.svg`，架构图随二进制分发。

### 文档

- 新增 `docs/architecture.svg`：L1–L7 分层栈、横向可选基础设施、
  一次调用链路、archtest 四条红线。
- README 中英文新增「架构」章节（架构图 + 七层职责表）与
  「内置文档服务」章节（用法、三种形态、路由表）。

## [v0.0.2] - 2026-12-07

### 新增

**`configs/<group>/` 布局** —— 一个协议一个目录，作为推荐的输入入口：

```text
configs/group/
├── group.proto          消息定义
├── group.server.toml    server 命令表 + port
└── group.client.toml    client 命令表 + port + target
```

- `group` 即用户的 service 名，**不再受白名单限制**（仅校验 Go 包名合法性）
- client / server 的命令由用户各自维护；框架只做并集去重，不校验两端一致性
- `[[group]]` 未声明时按 proto 文件名推导
- 文件名推导：`group.server.toml` → app `group-server`、type `server`、proto `group.proto`
- `prism config check` 校验七项：字段合法性、app 名唯一、`(type, port)` 唯一、
  proto 存在、client 的 target 指向 server、depends 有效、depends 无环
- 通过时输出拓扑排序后的启动顺序

**双端协议产物**

```text
protocol/group/
├── group.pb.go                 消息（package grouppb）
├── group.toml                  合成的命令表
├── server/group_prism.go       ServerService（独立 package）
└── client/group_prism.go       ClientService（独立 package）
```

双端胶水分包，避免 `NewMessage` / `Cmd*` 在同 package 重复声明。

**其他**

- `prism init` 创建 `configs/` 并在提示中优先引导新布局
- 隔离红线放行 `protocol/` 共享协议包
- `prism doc web` 内置文档服务（`/`、`/doc/<file>.md`、`/raw/<file>.md`）
- 版本号由 git 自动注入（`make cli` 带 commit/built）
- `docs/RELEASE.md` 发布流程

### 兼容性

`apps/<svc>/proto/<svc>.toml` 旧布局继续可用，`prism gen` 在 `configs/` 为空时回退到扫描 `apps/`。

## [v0.0.1] - 2026-12-07

首个发布版本。包含完整的「声明式协议 → 代码生成 → 单进程多服务装配」链路。

### 新增

**CLI 命令**

- `prism init` / `prism add` / `prism gen` / `prism check` / `prism doctor` 基础命令
- `prism proxy`：指定 prism 自身模块来源（本地目录 / 模块代理）
  - 默认走 GitHub，也可指向本地源码，`init` 自动写入 `replace`
- `prism doc web`：内置文档服务，文档通过 `go:embed` 打包进二进制
  - `prism doc export <目录>` 导出静态站点
  - 自带极简 Markdown 渲染，零第三方依赖
  - 路由：`/` 首页、`/doc/<file>.md` 渲染页、`/raw/<file>.md` 原文

**生成器**

- 按 group 生成四层目录：
  - `controller/<group>/` —— 协议入口与参数适配（生成器所有）
  - `service/<group>/` —— 业务实现（用户所有，仅首次生成）
  - `api.go` —— 对外接口，暴露各分组的 `Service`
  - `app_gen.go` —— 机械装配与路由注册
- 同一份 `.proto` 可被多个服务复用（`prism add --proto` 派生对端角色）
- 生成产物带 marker，手写文件拒绝覆盖；内容一致则跳过（保留 mtime）

**运行期**

- 单进程启动 N 个服务：先同步启动全部 server，再并发启动 client
- 请求应答配对（可选 `seq_field` 并发配对）、单向发送、周期任务
- 连接身份绑定（`bind_field`），断连自动解绑并触发 `OnOffline`
- 客户端断线退避重连
- 可选基础设施：`pkg/cache`（分片 TTL 缓存）、`pkg/db`（SQLite 主备双池）

**文档**

- `docs/USAGE.md`：主文档，0.Quickstart / 1.简介 / 2.关键字含义 / 3.Usage
- `docs/PARADIGM.md`：工程范式（N 服务单进程装配、四层职责、增量规则）
- `docs/LAYOUT.md`：逐文件清单与所有权速查
- `docs/ARCHITECTURE.md`、`docs/CLI.md`、`docs/INSTALL.md`、`docs/PATTERNS.md`

### 校验

生成期会拒绝以下情况（错误统一为 `[<layer>:<reason>] <detail> -> Hint: <fix>` 格式）：

- 未知 TOML 键（带拼写建议）
- `group` 不在白名单（`session` / `telemetry` / `order` / `remote_cmd`）
- 命令号超过 `0xFF`、命令号或消息名重复
- `no_reply` 命令又声明了应答
- 协议不是 proto3
- server 端没有 `bind_field`，或声明的 `bind_field` 多于一条
- `periodic` 命令的 `initiator` 不是 `client`
- `seq_field` / `bind_field` 字段类型不符

运行期校验：

- `client` 角色缺少 `client_id` 时启动即报错

### 已知限制

- 只支持 proto3（proto2 的标量指针语义与生成代码不兼容）
- 只支持 `cmd16` 分帧（命令号 1 字节，单协议最多 256 条命令）
- `group` 为固定白名单，不可自定义
- 修改协议后 `service/<group>/` 中的旧方法不会自动清理，需按编译错误手工处理
- 示例工程的 `.pb.go` 由不同版本的 `protoc-gen-go` 重新生成会产生格式差异（属正常）
