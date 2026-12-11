# Prism 自动化测试平台设计

> 设计稿 v0.1
>
> 目标：在 Prism 现有运行时之上，从 0 设计一个**契约驱动、Hook 观测、失败可回放**的自动化测试平台。
>
> 本文先回答三个问题：**现在有什么、还缺什么、第一版怎么落地**。

---

## 0. 一页结论

1. **Hook 是传感器，不是执行器。** 现有 `interaction.Hook` 能看见"消息发生了什么"，但不能控制"消息怎么发生"。故障注入、时间控制、确定性并发必须放在传输层 / 线协议层 / 中间件层，不能塞进 Hook。
2. **平台的核心不是 Web 界面，而是 TestKit。** 先把"环境编排 + 虚拟对端 + 探针 + 时间线断言 + 报告"做成可被 `go test` 和 CLI 复用的库；TestHub（存储、调度、看板）是第二阶段。
3. **默认进程内、内存传输；真实 TCP / 子进程只做接线验收。** 大部分用例应该在毫秒级、无端口冲突、可并行（隔离后）的环境里跑。
4. **用例只写契约符号，不写命令号。** `Login` / `LoginReq` / `PingAns` 来自 TOML + proto；命令号、配对关系、消息描述符由 `prism test manifest` 统一解析。
5. **现有 Hook 足够做 M0，但要做 M2 必须补 5 个接缝**：`Runtime.Addr()`、`Event` 的时间/关联字段、生命周期事件、生成物的 `NewWithOptions`、以及可注入的 `Transport/Wire/Middleware/Hook`。
6. **断言必须分四层**：单步回包、事件时间线、协议不变量、业务状态。只看 Hook 断言"消息出现过"会漏掉大量真实故障。

---

## 1. 目标与非目标

### 1.1 目标

- 一条命令跑完协议回归、业务主流程、故障恢复。
- 用例既可读（YAML），也可编程（Go SDK）。
- 失败时能回答：**哪个用例、哪一步、期望什么、实际收到什么、前后发生了什么**。
- CI 友好：JUnit XML、JSONL 事件日志、按 tag / shard 选择、失败重跑。
- 契约变更时能算出**受影响用例**，而不是全量重跑。
- 可扩展到故障注入、录制回放、性能/浸泡、协议兼容性。

### 1.2 非目标

| 不做 | 原因 / 替代 |
|---|---|
| 通用 UI 自动化 | 只测协议与业务语义，不测渲染 |
| 生产 APM | 生产观测用 `ToObserve` / OpenTelemetry |
| 内置压测引擎 | 先接 k6 / vegeta；TestKit 只提供协议驱动 |
| 在生成工程里塞测试逻辑 | 测试代码放 `autotest/`，生成物保持可重建 |
| 第一版就做多租户 TestHub | 先做 TestKit + CLI，平台化后置 |
| 把 Hook 改成控制面 | Hook 保持只读、旁路、非阻塞 |

---

## 2. 现有钩子盘点

### 2.1 钩子在运行时的位置

```text
                         ┌──────────────────────────────┐
                         │ 生成的 boot / handler        │
                         └──────────────┬───────────────┘
                                        │
  入站请求 ──► session.Peer ──► assembly.Start ──► interaction.Pipeline
                                        │                 │
                                        │                 ├─ Middleware（单层）
                                        │                 ├─ Handler
                                        │                 └─ Hook.OnFrame(in, 完成时)
                                        │
  入站应答 ──► session.Peer.SetObserver ─┴──► Hook.OnFrame(in, 无耗时)
                                        │
  出站请求 ──► interaction.Egress ───────┴──► Hook.OnFrame(out, 返回后)
  出站应答 ──► interaction.Egress ───────┴──► Hook.OnFrame(out, 返回后)
                                        │
  上下线   ──► assembly.onDisconnect ────┴──► Hook.OnFrame(leave)
```

对应代码：

| 位置 | 文件 | 作用 |
|---|---|---|
| Hook 接口 | `pkg/interaction/hook.go` | 只有一个 `OnFrame(Event)` |
| 入站请求 | `pkg/interaction/pipeline.go` | handler 完成后发 `Dir=in` |
| 出站 | `pkg/interaction/egress.go` | `Call/Send/Reply` 返回后发 `Dir=out` |
| 入站应答 | `pkg/assembly/bootstrap_run.go` | `Peer.SetObserver` 里补 `Dir=in` |
| 多播 | `pkg/assembly/observe.go` | `Runtime.Subscribe` + `frameFeed` |
| 上下线 | `pkg/assembly/bootstrap_peers.go` | 只有 `onDisconnect` 发 `leave` |
| 观测端点 | `pkg/assembly/observe.go` | `/api/state` `/api/events` `/api/meta` |
| 入站中间件 | `pkg/interaction/pipeline.go` | 单层、仅入站 |
| 契约模型 | `internal/generate/ir/model.go` | `Project / Service / Route` |

### 2.2 能力矩阵

| 能力 | 入口 | 现在能看到什么 | 对测试的价值 | 关键缺口 |
|---|---|---|---|---|
| 入站请求 | `Pipeline.Serve` → `Hook` | 命令号、消息名、Body、ClientID、耗时、handler 错误 | 断言业务处理结果、耗时、错误语义 | 没有开始时间；并发时事件是**完成序**，不是到达序 |
| 入站应答 | `Runtime.Start` 的 `Peer.SetObserver` → `Hook` | 客户端收到应答时的 Body | 断言回包、推送 | 没有耗时/错误；解码失败无错误；没有请求关联 |
| 出站请求/应答 | `Egress.Call/Send/Reply` → `Hook` | 命令号、消息名、Body、耗时、发送错误 | 断言发送、RTT、失败 | `Call` 的 `out` 事件在应答返回**之后**才发；没有 seq/trace |
| 多播订阅 | `Runtime.Subscribe` / `frameFeed` | 每帧事件 | 挂探针、日志、外部面板 | 同步扇出；慢订阅者阻塞帧路径；无丢弃统计/优先级 |
| 上下线 | `onDisconnect` → `feed.emitLeave` | 只有 `leave` | 离线断言 | 没有 `connect` / `join`；没有连接代次 `ConnID` |
| 默认日志 | `slogHook` | 每帧一行结构化日志 | 调试 | 不是稳定的事件模型，不适合断言 |
| 入站中间件 | `Blueprint.Middleware` | 可改 `Context`、拒绝请求、写值 | 鉴权、故障注入、trace 注入 | 仅入站；生成工程不暴露 |
| 会话观察 | `Peer.SetObserver` / `SetServeObserver` | 帧、处理结果 | 细粒度观测 | 被 assembly 占用；业务不可注入 |
| 内部操作 | `pkg/observe.Register` | DB / cache / proxy / session 的 `Op` + trace | 断言副作用、定位慢操作 | 全局总线；无 case 关联；依赖组件埋点 |
| 观测端点 | `Runtime.ToObserve` | `/api/state`、最近 500 帧、meta | 跨进程冒烟 | 窗口小；无 case/step 关联；需 `[ui]` 启用 |
| 契约 | `internal/generate/ir` | 路由、命令号、kind、bind、interval | 生成 manifest / 用例 / 覆盖率 | 只在构建时可用；需要导出成稳定格式 |

### 2.3 三个硬缺口

#### 缺口一：时间线顺序不可靠

`Egress.Call` 的结构是：

```go
start := time.Now()
err := e.call(...) // 阻塞到应答返回
e.hook.OnFrame(Event{Dir: "out", Dur: time.Since(start), Err: err})
```

所以客户端侧的事件顺序是：

```text
in  LoginAns   ← 应答先到
out LoginReq   ← 请求事件后发
```

`Pipeline.Serve` 同理：事件在 handler 完成后才发，多个并发请求的事件顺序是**完成顺序**，不是**到达顺序**。

**影响**：任何"先发 A 再收到 B"的时间线断言都会偶发失败。

**修法**：给 `Event` 增加 `At time.Time`，在动作开始时记录；探针按 `At` 排序，`Dur` 表示耗时。这样不需要把 `OnFrame` 改成 begin/end 两段事件。

#### 缺口二：没有关联键

`Event` 目前只有 `Dir / Cmd / ClientID / Msg / Body / Dur / Err`：

- 没有 `Seq`：`cmd32` 的多路复用关联号丢失。
- 没有 `ConnID`：同一 `ClientID` 重连后，新旧连接的事件无法区分。
- 没有 `TraceID`：handler 内部的 DB / cache / 日志无法和这一帧对上。
- 应答事件没有 `ReqCmd`：只能靠"命令号配对表"猜，遇到并发/重试就不准。

**影响**：并发用例、重连用例、端到端追踪都只能靠"顺序 + 时间"猜，脆弱。

**修法**：`Event` 增加 `At / Seq / ConnID / TraceID / ReqCmd`；`Peer` 增加稳定 `ID()`；`Egress` 通过可选接口拿 `ConnID`。

#### 缺口三：生成工程没有测试接缝

生成的 `internal/boot/<svc>/z_run.go` 里，`New` 直接写死（简化示意）：

```go
cfg := assembly.Config{Service: assembly.ServiceConfig{Addr: "127.0.0.1:19700"}}
bp := assembly.Blueprint{Protocol: Protocol{}, Transport: transportFor("tcp")}
rt, err := assembly.Build(cfg, bp)
```

测试拿不到：

- 随机端口 / `:0` 实际地址；
- `InProcessTransport`；
- 自定义 `Hook` / `Middleware`；
- 自定义 `Wire`（故障注入、录制）；
- 显式 `Clock`（时间控制）。

`Runtime.Subscribe` 能在 `New` 之后、`Start` 之前挂探针，这是目前最重要的可用入口；但仅靠它无法做故障注入和并行隔离。

**修法**：生成 `NewWithOptions`，把 `Addr / Transport / Wire / Hook / Middleware / Clock` 作为可选覆盖；`New` 保持原签名并委托给它。

### 2.4 今天就能做 vs 需要补接缝

| 测试类型 | 现在能做吗 | 依赖 |
|---|---|---|
| 登录 / 业务请求应答 | ✅ | `Runtime.Subscribe` + `session.Dial` + 生成 `Protocol` |
| 周期消息数量 / 间隔 | ✅（粗粒度） | Hook 的 `out` 事件 + `Eventually` |
| 多客户端在线 / 广播 | ✅ | `Runtime.Devices/IsOnline` + Hook |
| 业务错误 / 错误应答 | ✅ | `Event.Err` + 回包 Body |
| 契约静态一致性 | ✅ | `internal/generate/ir` |
| 严格时序 / 并发关联 | ⚠️ 需补 `At/Seq/ConnID` | Event v2 |
| 重连 / 租约精确断言 | ⚠️ 需补生命周期事件 | `connect/join/leave` |
| 故障注入（丢包/延迟/坏帧） | ⚠️ 需补 `NewWithOptions` 或字节代理 | Wire/Transport 注入 |
| 并行用例 / 端口隔离 | ⚠️ 需补 `Runtime.Addr` + 随机端口 | 接缝 |
| 字节级录制回放 | ⚠️ 需补 `Raw` | Event v2 可选 |

---

## 3. 设计原则

1. **观测与控制分离。** Hook 只记录，不阻塞、不改写、不注入；控制逻辑放中间件、Codec、Transport、Session 控制器。
2. **契约是唯一坐标系。** 用例用路由名/消息名，不用裸命令号；命令号只在 manifest 解析层出现。
3. **证据链优先。** 每个断言都要能输出：期望、实际、时间线切片、原始 payload、复现命令。
4. **确定性优先。** 默认 `InProcessTransport`、随机端口、临时目录、`Eventually` 而不是 `Sleep`；真实网络只作为独立 profile。
5. **一个用例一个隔离世界。** 进程内单实例、临时 DB、独立 cache 目录；并行只在不共享全局单例时开启。
6. **测试接缝不进入生产。** `pkg/testkit` 不被核心 import；生产二进制不挂测试 Hook；需要 build tag 的接缝用 build tag。
7. **先做能跑的，再做好看的。** CLI + JUnit + JSONL 先落地；HTML 时间线和 TestHub 后置。

---

## 4. 总体架构

```text
┌──────────────────────────────────────────────────────────────┐
│ 编写面 Authoring                                             │
│   YAML 用例   Go SDK   契约派生用例   golden / fixtures       │
└───────────────┬──────────────────────────────────────────────┘
                │ compile
┌───────────────▼──────────────────────────────────────────────┐
│ 计划面 Plan                                                  │
│   manifest（服务/路由/命令/描述符） + case → TestPlan         │
└───────────────┬──────────────────────────────────────────────┘
                │ execute
┌───────────────▼──────────────────────────────────────────────┐
│ 执行面 Harness                                               │
│   Env / Fixture    VirtualPeer    Driver    Fault    Clock    │
│   Probe(Hook)      Timeline       State snapshot             │
└───────────────┬──────────────────────────────────────────────┘
                │ evidence
┌───────────────▼──────────────────────────────────────────────┐
│ 判定面 Oracle                                                │
│   Step / Timeline / Invariant / Metric / Golden              │
└───────────────┬──────────────────────────────────────────────┘
                │ result
┌───────────────▼──────────────────────────────────────────────┐
│ 报告面 Report      JUnit / JSONL / HTML / artifacts           │
└───────────────┬──────────────────────────────────────────────┘
                │ later
┌───────────────▼──────────────────────────────────────────────┐
│ 平台面 TestHub     存储 / 调度 / 历史 / 看板 / 隔离           │
└──────────────────────────────────────────────────────────────┘
```

| 层 | 职责 | 不应该做什么 |
|---|---|---|
| Authoring | 用例、fixture、golden | 不直接拼命令号 |
| Plan | 解析 manifest、编译用例、选择用例 | 不启动服务 |
| Harness | 起停服务、连接对端、挂探针、注入故障 | 不做断言 |
| Oracle | 单步/时间线/不变量/指标/状态断言 | 不驱动网络 |
| Report | JUnit、JSONL、HTML、artifact | 不改测试结果 |
| TestHub | 存储、调度、历史、看板 | 不重新实现执行引擎 |

---

## 5. 执行模式

| 模式 | 连接 | 被测服务 | 速度 | 能测什么 | 局限 |
|---|---|---|---|---|---|
| `inproc-mem` | `pnet.InProcessTransport`（`mem://`） | 同进程，`NewWithOptions` | 毫秒级 | handler、路由、状态、并发 | 不经过真实 TCP/UDP |
| `inproc-tcp` | TCP loopback，随机端口 | 同进程 | 十毫秒级 | wire、session、连接生命周期 | 端口/进程隔离弱 |
| `subprocess` | 真实 TCP/UDP | 独立进程 | 百毫秒~秒级 | 启动、配置、信号、真实网络 | 拿不到进程内状态 |
| `remote` | 目标环境地址 | 已部署实例 | 取决于网络 | 部署冒烟、跨进程观测 | 不可控、不可回放 |

**默认策略**：

- 组件/业务主流程：`inproc-mem`。
- 连接/重连/租约/线格式：`inproc-tcp`。
- 启动/配置/信号/真实网络：`subprocess`，只在 nightly 或发布前跑。
- `remote` 只做冒烟，不作为主回归。

### 5.1 零改动 MVP 路径（今天就能跑）

不改 Prism 核心，也能完成第一版：

```go
// pb 是生成的 internal/pb/<group> 包；boot 是 internal/boot/<svc> 包。
// 1) 启动服务：New 只装配，Run 才联网
s, _ := echoServerBoot.New(logger)

// 2) 在 Start 之前挂探针
probe := testkit.NewProbe()
unsub := s.Runtime.Subscribe(probe)
defer unsub()

// 3) 启动
ctx, cancel := context.WithCancel(context.Background())
defer func() {
    cancel()
    _ = s.Stop(context.Background())
}()
go s.Run(ctx)
<-echoServerBoot.Ready() // 仅 server 有

// 4) 虚拟客户端：直接用生成的 Protocol、pb 常量和 Wire
p, _ := session.Dial(
    pnet.TCP{}, "127.0.0.1:19700",
    wire.Cmd16, // 按契约 codec 选 Cmd16 / Cmd32；custom 用 boot.FrameWire()
    echoServerBoot.Proto, "dev-001",
    func(*session.Peer) map[uint32]session.HandlerFunc { return nil },
)
req := &pb.LoginReq{DeviceMac: "AA:BB:CC:DD:EE:01"}
payload, _ := proto.Marshal(req)
raw, _ := p.Call(ctx, pb.CmdLoginReq, payload)
var ans pb.LoginAns
_ = proto.Unmarshal(raw, &ans)
```

这条路径的边界：

- 地址写死在契约里，用例只能串行跑；
- 只能用 TCP，不能用 `mem://`；
- 不能注入中间件 / 故障；
- 重连用例可以跑，但只能看 `leave` + 下一次登录帧，没有 `join`。

它足以支撑 M0（登录、业务、广播、错误、基础重连），也是后续实现的回归基线。

### 5.2 角色对称：被测端可能是 client

Prism 是双端框架，测试平台不能只假设"被测端是 server"：

| 被测端 | 平台角色 | 驱动方式 | 观测点 |
|---|---|---|---|
| server | 虚拟 client | `session.Dial` + 生成 `Protocol` | server 的 `Runtime.Subscribe` + 虚拟 client 的 `Peer.SetObserver` |
| client | 虚拟 server | `session.Listen` + 按脚本回包 | client 的 `Runtime.Subscribe` + 虚拟 server 的 handler |
| 双端 | 只做编排 | 触发 `boot.Run` / 进程启动 / API 调用 | 两端各挂一个 Probe，按 `Conn` / `TraceID` 合并时间线 |

`VirtualPeer` 是统一抽象：

```go
type VirtualPeer interface {
    Send(ctx context.Context, route string, body any) error
    Call(ctx context.Context, route string, body any, reply any) error
    Close() error
}
```

这样同一套 YAML 既能测 server 的 `Login` 处理，也能测 client 的 `Login` 重试逻辑；区别只在 fixture 里 `role` 和谁提供响应脚本。

---

## 6. 核心模型

### 6.1 Case / Step / Action

```go
type Case struct {
    ID      string
    Tags    []string
    Fixture Fixture
    Steps   []Step
    Assert  []Assert
}

type Step struct {
    Name    string
    Do      Do
    Expect  []Expect
    Timeout time.Duration
}

type Do struct {
    Kind  string // call | send | wait | fault | restart | snapshot | invoke
    From  string // peer 名
    To    string // peer 名；空表示由 route 推导
    Route string // TOML [[route]] name
    Msg   string // 也可以直接指定消息名
    Body  map[string]any
    Count int
    After string // 锚点：步骤名 / 事件
    Fault *FaultSpec
}
```

`Do` 用宽结构体而不是一堆接口，是为了 YAML 编译简单；Go SDK 可以在上面包一层类型安全的 builder。关键是**编译期把 `route`/`msg` 解析成命令号和消息描述符**，运行期不再查字符串。

`invoke` 用于同进程直接调用生成的 `API` / `Handler`，覆盖那些不适合走协议的 internal 分支；它绕过 wire，因此不会产生 frame 事件，断言要用返回值 + `state`，不要假装它验证了网络行为。

### 6.2 Event

TestKit 不直接把 `interaction.Event` 暴露给用例，而是规范化成自己的事件：

```go
type Event struct {
    N       uint64        // 探针内单调序号
    At      time.Time     // 动作开始时间（排序用）
    Case    string
    Service string
    Conn    string        // ConnID；没有时用 clientID + 连接代次
    Dir     string        // in | out | connect | join | leave
    Cmd     uint32
    Msg     string
    Seq     uint64
    TraceID string
    ReqCmd  uint32        // 应答帧对应的请求命令号
    Body    proto.Message // 可为 nil
    Raw     []byte        // 可选，录制/坏帧时用
    Dur     time.Duration
    Err     error
}
```

排序规则：

```text
主键 At（开始时间）
次键 N（探针序号，处理同一时刻）
```

为什么不是"按到达顺序"：Hook 是在动作完成后被调用的，只有 `At` 能还原逻辑顺序。`N` 只用于同一时刻的稳定排序。

### 6.3 Probe

```go
type Probe interface {
    interaction.Hook
    Wait(ctx context.Context, where Where) (Event, error)
    Count(where Where) int
    Snapshot() []Event
    Drops() uint64
}
```

实现约束：

- `OnFrame` 必须**非阻塞**：只做规范化 + 追加到环形缓冲，不做 JSON、不写盘、不等待断言。
- `Body` 只在断言时序列化；如果业务可能改写请求体，探针要配置 `CloneBody`。
- 环形缓冲有上限（例如 64K 事件），溢出计数 `Drops`；测试结束断言 `Drops()==0`，否则失败。
- 用 `sync.Mutex + slice + sync.Cond` 或预分配环形队列；不要用无界 append。
- `Wait` 在测试 goroutine 上阻塞，按 `Where` 匹配；超时返回已收集的时间线切片。
- `defer unsub()` 后要 `Drain`，避免测试结束后还有事件写入。
- 同一个 Probe 只挂一次：用 `NewWithOptions(Hook: probe)` 或 `Runtime.Subscribe(probe)`，不要两边都挂，否则事件重复。
- 优先 `Runtime.Subscribe`：`Blueprint.Hook` 是 `frameFeed` 的内层尾钩子，设置它会替换默认日志 Hook；生成工程也没有暴露它。

### 6.4 Timeline

时间线不是"日志列表"，而是可查询的证据：

```go
type Timeline struct {
    Events []Event
}

func (t Timeline) Between(a, b Event) []Event
func (t Timeline) ByConn(conn string) []Event
func (t Timeline) Requests() []Event
func (t Timeline) Replies() []Event
func (t Timeline) Unmatched() []Event
```

内置不变量：

- 每个请求最多一个应答（单向通知除外）；
- 应答必须晚于对应请求（按 `At`）；
- 声明了 `bind` 时，登录完成前不能有业务请求（服务端 `RequireLogin`）；
- 同一连接 `cmd32` 的 `Seq` 不重复；
- 连接关闭后不能有新帧；
- 周期任务的发送间隔不能明显小于契约 `interval`。

### 6.5 Env / Fixture

```go
type Env struct {
    Services map[string]*ServiceHandle
    Peers    map[string]VirtualPeer
    Probe    *ProbeSet
    TempDir  string
}

type ServiceHandle struct {
    Name    string
    Addr    string
    Runtime *assembly.Runtime
    Run     func(context.Context) error
    Stop    func(context.Context) error
    Ready   <-chan struct{}
}
```

启动顺序：

```text
1. 创建 TempDir（DB / cache / 日志 / artifact）
2. 分配端口或 mem 地址
3. 按 manifest 的 order / server-first 启动服务
4. 挂探针（必须早于 Start）
5. 等 Ready / 登录事件
6. 建立虚拟对端
7. 执行步骤
8. 逆序 Stop + unsub + 收集日志
```

隔离要点：

- 每个 case 一个 `TempDir`；DB / cache / 文件都放里面。
- 进程内单实例：不要依赖生成包的全局 `Runtime`，用 `Service.Runtime`。
- 端口：优先 `:0` + `Runtime.Addr()`；没有接缝时用端口 broker + 重试。
- 并行：默认 `-p 1`；只有 `inproc-mem` 且无全局单例时才开并行。
- **DB / cache 是进程级单例**：零改动路径下 `TempDir` 不能自动隔离它们；要么用 `NewWithOptions` 覆盖 DSN，要么子进程 + `cmd.Dir=TempDir`，否则只能串行并显式 reset。

### 6.6 Fault / Clock

故障分四层，不要都塞进 Hook：

| 层 | 能做什么 | 实现 |
|---|---|---|
| Transport | 延迟连接、拒绝连接、半关闭 | `pnet.Transport` 包装 |
| Wire / Codec | 丢帧、重复帧、改命令号、坏帧、超长帧 | `wire.Codec` 包装 |
| Interaction | handler 前拒绝、延迟、改 Context、注入错误 | `interaction.Middleware` |
| Session / Runtime | 断连、强制下线、租约过期、重连 | `Peer.Close/Fail`、`Runtime.Invalidate` |

时间控制：

- M0/M1 用真实短周期（例如 50ms / 100ms）+ `Eventually` 和容差。
- M2 再引入 `Clock` 接口（`Now / After / NewTicker`），注入 `Scheduler` 和 lease 清理。
- 不要在用例里写 `time.Sleep(2s)` 等固定时间；用事件等待 + 超时。

---

## 7. 用例 DSL

### 7.1 YAML 示例：登录 + 心跳

```yaml
id: echo/login-heartbeat
tags: [smoke, route:Login, route:Ping]

fixture:
  services:
    - name: echo_server
      addr: auto
  peers:
    - {name: c1, role: client, id: dev-001}

steps:
  - name: login
    call:
      from: c1
      route: Login
      body: {device_mac: "AA:BB:CC:DD:EE:01"}
    expect:
      reply: LoginAns
      body: {code: 0}       # 默认部分匹配
      within: 500ms

  - name: heartbeat
    wait:
      event: {service: echo_server, dir: in, route: Ping, from: c1}
      count: 3
      within: 2s

assert:
  - order:
      - {dir: out, route: Login, from: c1}
      - {dir: in, msg: LoginAns, service: echo_server}
      - {dir: in, route: Ping, service: echo_server}
  - metric: {name: ping_rtt, p95_max: 200ms}
  - never: {dir: in, msg: LoginAns, after: login, times: ">1"}
```

### 7.2 YAML 示例：断线重连

```yaml
id: echo/reconnect
tags: [recovery, route:Login]

fixture:
  services: [echo_server]
  peers:
    - {name: c1, role: client, id: dev-001, reconnect: 100ms}

steps:
  - call:
      from: c1
      route: Login
      body: {device_mac: "AA:BB:CC:DD:EE:01"}
    expect: {reply: LoginAns}

  - fault: {target: c1, action: close}

  - wait:
      event: {dir: out, route: Login, from: c1}
      count: 2
      within: 3s

  - wait:
      event: {dir: in, route: Ping, service: echo_server}
      count: 1
      within: 1s

assert:
  - order:
      - {dir: leave, from: c1}
      - {dir: join, from: c1}
      - {dir: out, route: Login, from: c1}
```

### 7.3 Go SDK

```go
func TestLoginHeartbeat(t *testing.T) {
    env := testkit.New(t, testkit.Project("../"))
    env.Start("echo_server")

    c := env.Peer("c1", testkit.RoleClient, testkit.ID("dev-001"))
    c.Call(ctx, "Login", testkit.Body{
        "device_mac": "AA:BB:CC:DD:EE:01",
    }).ExpectReply("LoginAns", testkit.Body{"code": 0})

    env.Probe("echo_server").Eventually(
        testkit.In("Ping").From("c1"), 3, 2*time.Second,
    )
}
```

### 7.4 命名与解析规则

| DSL 字段 | 解析方式 | 例子 |
|---|---|---|
| `route` | TOML `[[route]].name` | `Login` |
| `msg` | proto message 短名或全名 | `LoginReq` / `echo.LoginReq` |
| `from` / `to` | fixture 里的 peer 名或 service 名 | `c1` / `echo_server` |
| `body` | `protojson`，默认 `UseProtoNames`（snake_case） | `{"device_mac": "..."}` |
| `reply` | 该 route 的 `resp` 消息 | `LoginAns` |

规则：

- 一个用例里 `route` 和 `msg` 至少写一个；`route` 优先。
- 同一消息被多条 route 使用时，必须写 `route`，避免命令号歧义。
- 命令号、`req/resp` 配对、消息描述符全部由 manifest 提供。
- 未知字段默认报错；需要宽松时显式 `allow_unknown: true`。

### 7.5 断言类型

| 断言 | 证据 | 默认语义 |
|---|---|---|
| `reply` | 驱动返回值 + probe | 部分字段匹配，`within` 超时 |
| `event` | probe | 至少出现一次，可 `count`/`within` |
| `order` | probe 时间线 | 按 `At` 排序后子序列匹配 |
| `never` | probe 时间线 | 在 `after` 锚点之后不得出现 |
| `metric` | probe 的 `Dur`/间隔 | p50/p95/max，带容差 |
| `state` | DB / cache / HTTP API | 轮询到稳定值 |
| `invariant` | 整条时间线 | 协议级不变量，见 6.4 |
| `golden` | 规范化 JSON | 全量比较，支持 mask |

失败输出必须包含：

```text
case: echo/login-heartbeat
step: heartbeat
expect: event in Ping count>=3 within 2s
actual: 1 event (1.8s 内)
timeline:
  12:00:01.001 out LoginReq   c1
  12:00:01.020 in  LoginAns   echo_server
  12:00:01.120 in  PingReq    echo_server
replay: prism test run --case echo/login-heartbeat --seed 12345
```

---

## 8. 契约驱动

### 8.1 Manifest

`prism test manifest` 从 `internal/generate/ir` 导出稳定 JSON + proto 描述符：

```json
{
  "module": "example.com/demo",
  "descriptors": "descriptors.pb",
  "services": [
    {
      "name": "echo_server",
      "role": "server",
      "scheme": "tcp",
      "addr": "127.0.0.1:19700",
      "codec": "cmd16",
      "proto": "echo.proto",
      "routes": [
        {
          "name": "Login",
          "from": "client",
          "req": "LoginReq",
          "req_full": "echo.LoginReq",
          "req_cmd": 1,
          "resp": "LoginAns",
          "resp_full": "echo.LoginAns",
          "resp_cmd": 129,
          "kind": "once",
          "bind": "device_mac"
        }
      ]
    }
  ]
}
```

`descriptors.pb` 是 `protoc --descriptor_set_out --include_imports` 的产物，TestKit 用 `protodesc.NewFiles` + `dynamicpb` 构造消息，不依赖生成工程的 `pb` 包。这样远程/跨语言驱动也能工作。

### 8.2 静态一致性

| 检查 | 证据 | 失败示例 |
|---|---|---|
| `req/resp` 消息存在 | descriptor | `LoginReq` 拼写错误 |
| 命令号唯一 | manifest | 两条 route 都用 `0x01` |
| 应答配对完整 | manifest | 有 `resp` 无 `resp_cmd` |
| `bind` 字段是标量 | descriptor | `bind` 指向 message |
| `kind` 与方向一致 | manifest | server 侧写 `emit` |
| 生成常量与契约一致 | `z_codec.go` / `z_prism.go` | 手改生成物导致漂移 |
| handler 表完整 | `z_handler.go` | 新增 route 未生成 handler |
| proto 兼容 | `buf breaking` / descriptor diff | 删除字段、改类型 |
| 路由覆盖率 | 用例标签 + probe | 某条 route 从未被测 |

### 8.3 覆盖率与影响分析

**协议覆盖率**：每条 route / 每个消息 / 每个 `kind` 至少被一条用例覆盖。用 manifest 的 route 列表减去 probe 实际见到的 `(service, cmd, dir)`，输出未覆盖清单。

**影响分析**：

```text
git diff → TOML/proto 变化 → manifest diff → changed routes/messages
        → 用例标签（route:Login / msg:LoginReq）→ 选中用例
```

CI 默认跑 `--changed`，nightly 跑全量。这样契约一改，只跑真正受影响的用例。

### 8.4 脚手架的边界

`prism test scaffold` 可以按 route 生成 happy-path 骨架：

- 每个入站 route 一个 `call + expect reply`；
- 每个 `periodic` route 一个 `wait count`；
- 每个 `bind` route 一个登录前置；
- 每个 `notify` route 一个 `send + expect no reply`。

但**不要自动生成断言值**。payload 的业务含义只能由人补；脚手架只负责把"结构和命令号"摆对。

---

## 9. 故障注入与确定性

### 9.1 推荐架构：帧级代理

对真实 TCP 用例，最干净的注入点不是 Hook，而是一个帧级代理：

```text
Driver ──TCP──► FaultProxy ──TCP──► SUT
                   │
                   ├─ 用 wire.Codec 解帧
                   ├─ 按规则 drop / delay / duplicate / corrupt / reorder
                   └─ 重新编码后转发
```

优点：

- 不需要改生成工程；
- 能测真实 wire / session 行为；
- 规则可按方向、命令号、第 N 帧、每 N 帧匹配；
- 可复现（固定 seed / 固定 nth）。

内置 `cmd16 / cmd32` 直接用 `wire.Cmd16 / Cmd32`；`custom` 由工程 adapter 提供 `boot.FrameWire()`。

### 9.2 进程内注入

需要 `NewWithOptions` 才能做：

```go
s, _ := echoServerBoot.NewWithOptions(logger, assembly.Options{
    Addr:       "mem://echo",
    Transport:  pnet.NewInProcessTransport(),
    Wire:       faultyCodecFactory(wire.Cmd16, rules),
    Hook:       probe,
    Middleware: []interaction.Middleware{faultMW},
})
```

`Transport` 由 `Env` 持有，被测服务和虚拟对端共享同一个实例；否则 `mem://` 地址无法互相发现。

### 9.3 故障类型

| 类型 | 作用层 | 语义 |
|---|---|---|
| `drop` | wire | 丢弃指定帧，对端表现为超时/重试 |
| `duplicate` | wire | 重复投递，测幂等 |
| `delay` | wire / transport | 延迟 N ms，测超时/租约 |
| `corrupt` | wire | 坏 CRC/长度，触发 `ErrBadFrame` |
| `reorder` | wire | 缓冲后交换顺序，测乱序 |
| `close` | session | 直接断连，测重连 |
| `reject` | middleware | handler 前返回错误，测错误应答 |
| `lease` | runtime | 强制租约过期，测离线 |
| `slow` | middleware | handler 内 sleep，测超时/背压 |

### 9.4 确定性清单

- 端口：`auto` → `:0` + `Runtime.Addr()`；没有接缝时用端口 broker + 重试。
- 目录：每个 case `t.TempDir()`；DB/cache 不共享。
- 时间：短周期 + `Eventually`；M2 再上虚拟时钟。
- 随机：所有随机故障必须带 seed，失败输出 seed。
- 并发：`cmd16` 同一命令单在途，用例默认串行该命令；要并发就换 `cmd32`。
- 顺序：断言用 `At` 排序，不用事件到达顺序。

---

## 10. 平台工程结构

### 10.1 Prism 仓库内

```text
prism/
├── pkg/testkit/              # 公开测试库，生成工程会 import
│   ├── manifest.go           # manifest + descriptor 加载
│   ├── event.go              # 规范化事件
│   ├── probe.go              # Hook 探针
│   ├── plan.go               # Case / Step / Do
│   ├── action.go             # call / send / wait / fault / restart
│   ├── expect.go             # 断言
│   ├── env.go                # 服务编排 / 隔离
│   ├── peer.go               # 虚拟客户端 / 虚拟服务端
│   ├── fault.go              # 帧级故障
│   ├── clock.go              # 可选时钟
│   ├── report_junit.go
│   └── report_jsonl.go
├── internal/testgen/         # CLI 专用：YAML→Plan、脚手架、manifest
└── cmd/prism/test.go         # prism test 子命令
```

架构红线：

```text
pkg/net, pkg/wire, pkg/session, pkg/interaction, pkg/assembly
    ↛ pkg/testkit

pkg/testkit → 上述核心包（允许）
```

`archtest` 增加这条断言，防止测试库反向污染运行时。

### 10.2 生成工程内

```text
<project>/
├── autotest/
│   ├── adapters_test.go      # 生成：import boot，注册服务
│   ├── suite_test.go         # 生成一次：testkit.RunDir
│   ├── manifest.json         # 生成：prism test manifest
│   ├── descriptors.pb        # 生成：proto 描述符
│   ├── cases/                # 手写 YAML
│   ├── golden/               # 手写/更新
│   └── fixtures/             # 种子数据
```

`adapters_test.go` 是唯一的工程胶水：

```go
// 示意：真实代码由 prism test scaffold 生成，pb / boot 的导入路径按工程填。
func init() {
    testkit.Register("echo_server", testkit.ServiceSpec{
        New: func(logger *slog.Logger, opt testkit.Options) (testkit.Service, error) {
            s, err := echoboot.NewWithOptions(logger, opt.Assembly())
            if err != nil {
                return nil, err
            }
            // codec 由 manifest 决定：cmd16/cmd32 用内置工厂；
            // custom 时由 adapter 额外传 echoboot.FrameWire()。
            return testkit.WrapService(s, echoboot.Proto), nil
        },
        Ready: echoboot.Ready,
    })
}
```

`suite_test.go`：

```go
func TestPrismSuite(t *testing.T) {
    testkit.RunDir(t, "cases", testkit.Project("../"))
}
```

### 10.3 CLI

```bash
prism test manifest                 # 生成 manifest.json + descriptors.pb
prism test scaffold                 # 按 route 生成用例骨架
prism test run                      # 跑 autotest/cases
prism test run --changed            # 只跑契约变更影响的用例
prism test run --junit out.xml      # CI 报告
prism test run --shard 1/4          # 分片
prism test record --case ...        # 录制事件（后续）
prism test replay --case ...        # 回放（后续）
prism test coverage                 # 路由覆盖率
```

`prism test run` 不直接 import 用户工程；它优先 shell out 到 `go test ./autotest -json`，把结果转成 JUnit/HTML。这样：

- 复用 `go test` 的并行、超时、缓存、`-race`；
- 不把用户工程编译进 CLI；
- 生成的 `adapters_test.go` 负责真正的服务装配。

远程模式（`--target staging`）走独立 runner，不经过 `go test`。

### 10.4 TestHub 最小模型（后置）

等 TestKit 稳定后再做，避免"平台跑不动用例"：

```text
CaseRepo（Git / DB） → RunQueue → RunnerAgent → ResultStore
                                      │              │
                                      └── ArtifactStore（JSONL / 日志 / 截图）
Scheduler / Trigger（CI / cron / 手动） → Web UI（时间线 / 趋势 / flaky）
```

| 实体 | 关键字段 |
|---|---|
| `Project` | id、repo、contract 版本 |
| `Suite` | id、project、cases、tags |
| `Case` | id、yaml、owner、tags |
| `Run` | id、suite、commit、env、seed、状态 |
| `Result` | run、case、step、expected、actual、耗时 |
| `Artifact` | run、类型、URI、保留期 |
| `Flake` | case、最近 N 次结果、首次/最近失败 |

最小 API：

```text
POST /api/runs           触发一次运行
GET  /api/runs/:id       运行状态 + 结果摘要
GET  /api/runs/:id/events 事件时间线
GET  /api/cases          用例列表 / 覆盖标签
GET  /api/flakes          flaky 排名
```

部署建议：runner agent 跑在 CI 或 K8s Job 里，和被测环境同网；结果存 Postgres，artifact 存对象存储；Web 只读，不承担执行。第一版不做多租户/RBAC，但表结构预留 `tenant_id`。

---

## 11. 需要 Prism 补的接缝

按优先级排列。P0 不补也能做 M0，但 M2 之前必须补。

### P0：事件模型

```go
// pkg/interaction/hook.go
type Event struct {
    Dir      string
    Cmd      uint32
    ClientID string
    Msg      string
    Body     proto.Message
    Dur      time.Duration
    Err      error

    // 新增
    At      time.Time // 动作开始时间，排序用
    Seq     uint64    // cmd32 关联号；cmd16 为 0
    ConnID  string    // 连接代次标识
    TraceID string    // handler / call 的 trace
    ReqCmd  uint32    // 应答帧对应的请求命令号；0 表示不是应答
}
```

填充点：

| 字段 | 请求入站 | 应答入站 | 出站 |
|---|---|---|---|
| `At` | `Pipeline.Serve` 的 `start` | `SetObserver` 收到帧时 | `Egress` 的 `start` |
| `Seq` | `c.Seq` | `f.Seq` | 可选；`Conn` 能给出时填 |
| `ConnID` | `Peer.ID()` | `Peer.ID()` | 可选 `ConnID()` 接口 |
| `TraceID` | `trace.From(c.Ctx())` | 空（wire 不携带） | `trace.From(ctx)` |
| `ReqCmd` | 0 | `Protocol.RequestOf(f.Cmd)` | 0 |

兼容性：新增字段，不破坏现有结构体字面量。

### P0：Runtime.Addr

```go
func (r *Runtime) Addr() string {
    if r.srv != nil {
        return r.srv.Addr()
    }
    return r.cfg.Service.Addr
}
```

用途：`:0` 启动后拿实际端口；测试编排不猜端口。

### P0：生命周期事件

- `Start` 的 `build` 回调里发 `Dir=connect`；
- 服务端 `onLogin` 发 `Dir=join`；客户端首次登录在生成 `onReply` / 收到 `LoginAns` 的路径补一条，重连则复用 `onLogin` 入口；
- `onDisconnect` 已有 `Dir=leave`；
- 默认 `slogHook` 对非 frame 事件做摘要，不要按帧打印。

这样重连用例可以断言：

```text
leave(c1) → join(c1) → LoginReq → LoginAns → PingReq
```

### P1：生成物 NewWithOptions

```go
// pkg/assembly
type Options struct {
    Addr       string
    Transport  pnet.Transport
    Wire       wire.CodecFactory
    Hook       interaction.Hook
    Middleware []interaction.Middleware
    Clock      Clock // 可选
}

func BuildWithOptions(cfg Config, bp Blueprint, opt Options) (*Runtime, error)
```

生成物：

```go
func New(logger *slog.Logger) (*Service, error) {
    return NewWithOptions(logger, assembly.Options{})
}

func NewWithOptions(logger *slog.Logger, opt assembly.Options) (*Service, error) {
    // 原有装配逻辑；用 opt 覆盖 cfg.Addr / bp.Transport / bp.Wire / bp.Hook / bp.Middleware
}
```

兼容性：`New` 签名不变；旧调用方无感。

### P1：Peer ID

```go
type Peer struct {
    id uint64 // 原子自增，进程内唯一
}

func (p *Peer) ID() string
```

用途：同一 `ClientID` 重连后区分新旧连接。没有它时，TestKit 只能用 `join/leave` 事件推断代次。

### P2：Clock 与 Raw

- `Clock`：注入 `interaction.Scheduler` 和 lease 清理，做虚拟时间/时间旅行。
- `Raw`：`Event.Raw []byte`，录制/回放坏帧和未知命令；默认关闭，避免拷贝开销。
- `ToObserve` 窗口可配置，支持流式（SSE/WebSocket），供远程 runner 消费。

### 不建议做的改动

- 不要把 `Hook` 改成可以修改事件/阻断帧；会破坏"观测不影响主流程"的红线。
- 不要让核心 import `pkg/testkit`；测试库只能单向依赖核心。
- 不要给 `Event` 加大量业务字段；规范化在 TestKit 层做。

---

## 12. 路线图

> 粗略人力估算，按 1–2 人投入；实际以团队为准。

### M0：可见（1–2 人周）

- `pkg/testkit`：`Event` / `Probe` / `Manifest` / `Env` 最小实现。
- `prism test manifest`：复用 `internal/generate/ir`，导出 JSON + descriptors。
- `autotest` 模板：`adapters_test.go` + `suite_test.go`。
- 5 条用例：登录、业务请求、周期消息、广播、错误应答。
- `go test ./autotest` + JSONL 事件日志。

验收：一条命令跑 5 条用例；失败输出时间线切片。

### M1：可写（2–3 人周）

- YAML 编译器、`Action` / `Expect` 完整。
- JUnit / HTML 报告。
- tag / shard / 重试 / `--changed`。
- `prism test scaffold` + 契约一致性检查。
- `pkg/testkit` 与 `archtest` 红线。

验收：QA 不改 Go 也能新增一条 route 用例；CI 能按契约变更选测。

### M2：可控（3–4 人周）

- P0/P1 接缝：`Event` v2、`Runtime.Addr`、生命周期、`NewWithOptions`。
- 帧级故障代理 + 进程内注入。
- 重连 / 租约 / 多客户端 / 坏帧 / 超时套件。
- 并行隔离（`inproc-mem` + 随机端口 + 临时目录）。

验收：重连套件稳定通过 100 次；故障矩阵可复现。

### M3：可回放 / 平台化（4+ 人周）

- 录制/回放（JSONL + 原始 payload + 脱敏）。
- 路由覆盖率、影响分析、flaky 检测。
- TestHub MVP：用例存储、调度、历史、看板。
- 远程 runner / staging 冒烟。

验收：线上/预发录制的一条 trace 可在本地回放并比对；CI 能看到覆盖率和趋势。

---

## 13. 风险与边界

| 风险 | 影响 | 缓解 |
|---|---|---|
| 慢订阅者阻塞帧路径 | 测试超时、业务变慢 | Hook 内只入队；Drops 计数；慢订阅告警 |
| 事件顺序误判 | 偶发失败 | `At` 排序 + 关联键；断言区间而非精确顺序 |
| 时间型用例不稳 | CI 噪声 | 短周期 + 容差 + `Eventually`；M2 虚拟时钟 |
| `cmd16` 单在途 | 并发用例误报 | 按命令串行；并发改用 `cmd32` |
| 生成包全局 `Runtime` | 同进程多实例冲突 | 用 `Service.Runtime`；一进程一实例；并行用子进程 |
| 固定地址 / 端口冲突 | 并行失败 | `Runtime.Addr` + `:0`；端口 broker 兜底 |
| DB / cache 单例 | 状态泄漏 | 临时目录 / 子进程隔离；显式 reset |
| 自定义 codec 驱动不会解码 | 虚拟对端无法通信 | 工程 adapter 提供 `FrameWire()`；代理复用 |
| 测试 Hook 进生产 | 安全 / 性能 | `pkg/testkit` 不被核心 import；生产不挂测试 Hook |
| 只断言"消息出现过" | 漏掉状态错误 | 四层断言：回包 + 时间线 + 不变量 + 状态 |
| 过度断言实现细节 | 重构即失败 | 断言契约行为与可观察状态，不测私有函数 |
| 用例/日志带敏感数据 | 泄漏密钥、设备号 | 用例用变量/环境注入；录制前按字段脱敏；artifact 设保留期 |

---

## 14. 与现有工具的关系

| 工具 | 用途 | 关系 |
|---|---|---|
| `go test` | 执行、并行、超时、`-race` | TestKit 的基底，不重造 |
| `testify` | 断言辅助 | 可选；TestKit 自己产出证据链 |
| `Toxiproxy` | TCP 字节级故障 | 可接；帧级故障用 Prism `wire.Codec` 代理 |
| `k6` / `vegeta` | 压测 | 不替代；TestKit 负责协议正确性 |
| `buf` | proto 兼容性 | 集成到契约检查 |
| `JUnit` | CI 报告 | 直接生成 |
| `OpenTelemetry` | trace / metrics | 可选导出；`TraceID` 已是桥梁 |
| `Allure` | 报告 UI | 可选；先保证 JUnit + JSONL |

---

## 15. 今天开始的第一步

按顺序做，避免一上来写平台：

1. **冻结事件模型**：先定 `Event` 字段（即使 P0 还没实现），后续所有断言按它写。
2. **写 `pkg/testkit` 的 `Recorder`**：只做 `OnFrame` 入环形缓冲 + `Wait/Count/Snapshot`。
3. **加 `prism test manifest`**：复用 `internal/generate/ir`，输出 JSON + `descriptors.pb`。
4. **生成 `autotest/adapters_test.go`**：用 `boot.New` + `boot.Ready` + `Runtime.Subscribe` 跑通零改动路径。
5. **写 3 条用例**：登录、心跳、断线重连。
6. **加 `make test-e2e`**：`go test ./autotest -race -count=1`。
7. **加 archtest 红线**：核心包不得 import `pkg/testkit`。

做完这 7 步，你得到的是一个**能跑、能定位、能进 CI** 的测试内核；之后再补接缝、故障、回放和平台。

---

## 16. 开放问题

1. 用例作者是开发还是 QA？如果是 QA，YAML/表达式能力要更强；如果是开发，Go SDK 优先。
2. 第一版是否需要远程 / staging 执行？如果需要，manifest + 动态消息必须优先于 Go SDK。
3. 是否需要字节级回放？如果需要，`Event.Raw` 和脱敏策略要提前设计。
4. 被测服务是否只有 Go？如果是多语言，`prism test` 必须走独立 runner + 网络驱动，不能依赖 `go test`。
5. 故障注入需要多细？只测超时/断连，还是包括乱序/重复/坏帧？
6. TestHub 是多租户还是单团队？这决定存储、权限和 artifact 保留策略。
7. 是否需要把测试结果回写契约覆盖矩阵？这会影响 manifest 的稳定性和 CI 集成方式。
