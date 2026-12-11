package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// SkeletonEmitter 生成 services/<svc>/ 的业务骨架。
//
// 所有产物策略均为 CreateIfMissing：已存在则一字节不动，
// 这是「手写代码永不被覆盖」的机制保证（而非约定）。
type SkeletonEmitter struct {
	// Descs 是协议名 → 描述（用于推导消息类型）。
	Descs map[string]*codec.ProtoDesc
}

// Name 实现 Emitter。
func (SkeletonEmitter) Name() string { return "skeleton" }

// descFor 返回该服务的协议描述。
func (e SkeletonEmitter) descFor(svc ir.Service) *codec.ProtoDesc {
	if e.Descs == nil {
		return nil
	}
	return e.Descs[protoStem(svc.Proto)]
}

// Emit 实现 Emitter。
func (e SkeletonEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	out := []Artifact{}
	// 项目 README 只首次生成：业务往往要补自己的部署说明。
	if readme, err := emitProjectReadme(p); err != nil {
		return nil, err
	} else {
		out = append(out, Artifact{Path: "README.md", Content: readme, Policy: CreateIfMissing})
	}
	for _, svc := range sortedService(p) {
		files, err := e.emitServiceTree(p, svc)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", svc.Name, err)
		}
		out = append(out, files...)
	}
	return out, nil
}

// apiPolicy 决定 api.go 的落盘策略。
//
// 有 public 路由时它是纯生成物（public 方法随契约变），每次覆盖；
// 否则交给业务手写，只在缺失时生成骨架。
func apiPolicy(svc ir.Service) Policy {
	if len(svc.PublicRoutes()) > 0 {
		return Overwrite
	}
	return CreateIfMissing
}

// emitServiceTree 生成一个服务的四层骨架。
func (e SkeletonEmitter) emitServiceTree(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name

	infra, err := e.emitToolsPkgs(p, svc)
	if err != nil {
		return nil, err
	}
	session, err := emitSession(p, svc, e.descFor(svc))
	if err != nil {
		return nil, err
	}
	api, err := e.emitAPI(p, svc)
	if err != nil {
		return nil, err
	}
	hFiles, err := e.emitHandlerPkg(p, svc)
	if err != nil {
		return nil, err
	}

	// infra 是纯生成物（每个工具一个单例文件）：必须随框架版本覆盖，
	// 否则升级后 app/boot 用到新 API 而旧文件还停在上一个版本。
	out := append([]Artifact{}, infra...)
	out = append(out,
		Artifact{Path: dir + "/handler/z_session.go", Content: session, Policy: Overwrite},
		Artifact{Path: dir + "/api.go", Content: api, Policy: apiPolicy(svc)},
	)
	out = append(out, hFiles...)

	// model：扫描 TOML 同目录的 *.sql，生成带方法的结构体。
	modelFiles, err := emitModelPkg(p, svc, p.SQL[svc.Name])
	if err != nil {
		return nil, err
	}
	out = append(out, modelFiles...)
	return out, nil
}

// prefixComma 把参数列表拼成 ", a, b" 形式（为空时返回空串）。
func prefixComma(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return ", " + strings.Join(args, ", ")
}

// echoPair 是请求字段 → 响应同名字段。
type echoPair struct{ req, resp string }

// emitProjectReadme 生成项目 README.md。
//
// 写作约束：先说「怎么跑」「改哪里」，底层原理与完整目录树放最后。
// 只首次生成，业务可自由补充部署与运维说明。
func emitProjectReadme(p *ir.Project) ([]byte, error) {
	var b strings.Builder
	mod := moduleName(p.Module)

	// ① 一句话定位
	roles := map[string][]string{}
	for _, svc := range sortedService(p) {
		r := "服务端"
		if svc.Role == ir.RoleClient {
			r = "客户端"
		}
		roles[r] = append(roles[r], fmt.Sprintf("`%s`（%s://%s）", svc.Name, svc.Scheme, svc.Addr))
	}
	b.WriteString("# " + mod + "\n\n")
	b.WriteString("基于 [prism](https://github.com/lucas-sw/prism) 生成的双端工程。")
	b.WriteString("包含 " + itoa(len(p.Services)) + " 个服务：")
	var roleParts []string
	for _, r := range []string{"服务端", "客户端"} {
		if list, ok := roles[r]; ok {
			roleParts = append(roleParts, r+" "+strings.Join(list, "、"))
		}
	}
	b.WriteString("\n\n" + strings.Join(roleParts, "；") + "。\n")

	// ② 快速启动
	b.WriteString(`
## 快速启动

**依赖**：Go 1.21+、` + "`protoc`" + ` 与 ` + "`protoc-gen-go`" + `（` + "`prism doctor`" + ` 可自检）。

` + "```bash\n" + `prism generate      # 生成 app/ 并按需补 services/ 骨架
go mod tidy
go run .       # 同时拉起全部服务
` + "```\n" + `
看到每个服务的 ` + "`banner`" + ` 与 ` + "`listen`" + `/` + "`dial`" + ` 日志即为启动成功；
收发帧会以 ` + "`frame`" + ` 日志实时打印（含命令号、消息名、耗时、结果）。

`)

	// ③ 开发指南
	b.WriteString(`## 开发指南：代码写在哪

| 位置 | 作用 | 谁维护 |
|---|---|---|
`)
	for _, svc := range sortedService(p) {
		b.WriteString(fmt.Sprintf("| `services/%s/handler/<msg>.go` | %s 的业务方法（一报文一文件） | 你 |\n", svc.Name, svc.Name))
	}
	b.WriteString(`| ` + "`services/<svc>/handler/z_session.go`" + ` | 出站会话 Send / SendNoReply | 生成器（勿改） |
| ` + "`services/<svc>/handler/z_timer.go`" + ` | 每条周期任务的默认间隔 | 你 |
| ` + "`services/<svc>/handler/handler.go`" + ` | ` + "`Handler`" + ` 结构体（可加业务字段） | 你 |
| ` + "`services/<svc>/api.go`" + ` | 对外门面（` + "`public`" + ` 路由自动生成） | 你或生成器 |
| ` + "`app/common`" + ` / ` + "`app`" + ` | 日志与跨服务门面（用户可见） | 生成器（勿改） |
| ` + "`internal/**`" + ` | 编解码、注册表、启动编排、pb | 生成器（勿改，可随时删除重建） |
| ` + "`proto/**`" + ` | 契约（消息 + 路由 + 端口） | 你 |

最简接入：在 ` + "`services/<svc>/handler/`" + ` 下补方法体即可。
业务方法第一个参数是标准 ` + "`context.Context`" + `；依赖在 ` + "`Handler`" + ` 上：
` + "`h.Session`" + ` / ` + "`h.SetTimer`" + `，缓存与数据库用 ` + "`infra.Cache()` / `infra.DB()`" + `。

` + "```go\n" + `// 入站：收 + 回
func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error) {
    return &pb.LoginAns{Ok: true}, nil
}

// 出站：周期发送（Timer 决定间隔）
func (h *Handler) Ping(ctx context.Context) error {
    var ans pb.PingAns
    return h.Session.Send(ctx, pb.CmdPing, &pb.PingReq{Ts: time.Now().Unix()}, &ans)
}
` + "```\n" + `
新增一条消息：改 ` + "`proto/`" + ` 里的 ` + "`[[route]]`" + ` 后重跑 ` + "`prism generate`" + `，
会生成对应文件；已存在的文件永不覆盖。

`)

	// ④ 核心配置
	b.WriteString(`## 核心配置

契约文件：` + "`proto/<group>/<group>.<server|client>.toml`" + `。

| 键 | 说明 |
|---|---|
| ` + "`listen` / `dial`" + ` | 端点与角色（二选一），如 ` + "`tcp://0.0.0.0:9000`" + ` |
| ` + "`codec`" + ` | 线格式：` + "`cmd16`" + ` / ` + "`cmd32`" + ` / ` + "`[codec] type=\"custom\"`" + ` |
| ` + "`[[route]] from/req/resp`" + ` | 谁发起、请求与应答消息；省略 ` + "`resp`" + ` 即单向 |
| ` + "`req_cmd` / `resp_cmd`" + ` | 命令号 |
| ` + "`kind`" + ` | 处理器形态：` + "`handle`" + `（收+回）/` + "`notify`" + `（只收）/` + "`once`" + `（一次性发）/` + "`periodic`" + `（周期发） |
| ` + "`interval` / `interval_from`" + ` | 周期默认值与「应答里可改周期」的字段名 |
| ` + "`[[task]] name/interval`" + ` | 不绑报文的本地周期任务 |
| ` + "`[cache]` / `[db]`" + ` | 服务级缓存与 SQLite；未启用则不生成代码 |

其余键与默认值见框架文档《TOML 关键字参考》。

`)

	// ⑤ 运维与观测
	b.WriteString(`## 运维与观测

` + "```bash\ngo run .          # 前台运行（Ctrl-C 优雅退出）\n" + `go build -o app . && ./app &   # 后台运行
` + "```\n\n" + `- 日志：stdout，结构化 ` + "`slog`" + `（` + "`banner`" + ` / ` + "`listen`" + ` / ` + "`online`" + ` / ` + "`frame`" + ` / ` + "`serve`" + `）
- 退出信号：` + "`SIGINT` / `SIGTERM`" + `，框架按「停止收包 → 等待在途 → 停调度 → 关连接」有序关闭
- 设备在线状态：` + "`online`" + ` / ` + "`offline`" + ` 日志；业务用 ` + "`ctx.Session.Send`" + ` 的返回错误感知断线

`)

	// ⑥ 延伸阅读
	b.WriteString(`## 延伸阅读

- ` + "`prism doc web`" + ` 打开内置文档（关键字、分层、使用手册）
- 框架仓库：https://github.com/lucas-sw/prism
`)
	return []byte(b.String()), nil
}

// moduleName 取 module 路径最后一段作为项目名。
func moduleName(module string) string {
	if i := strings.LastIndex(module, "/"); i >= 0 {
		return module[i+1:]
	}
	return module
}

// itoa 避免为一行格式化引入 strconv。
func itoa(n int) string { return fmt.Sprintf("%d", n) }
