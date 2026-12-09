package emitter_test

import (
	"go/parser"
	"go/token"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/emitter"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// svc 构造一个服务。
func svc(role ir.Role, codecType string) ir.Service {
	s := ir.Service{
		Name: "echo_" + string(role), Role: role, Scheme: "tcp", Addr: "127.0.0.1:19700",
		Reconnect: 2 * time.Second, Timeout: 5 * time.Second, Proto: "/p/echo.proto",
		Codec: ir.CodecSpec{Type: codecType},
	}
	return s
}

// route 构造一条路由。
func route(name string, from ir.Role, unary bool, cmd, resp uint32) ir.Route {
	r := ir.Route{Name: name, From: from, Req: name + "Req", Cmd: cmd, HasCmd: true}
	if !unary {
		r.Resp = name + "Ans"
		r.RespCmd = resp
		r.HasResp = true
	}
	return r
}

// desc 构造协议描述。
func desc() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"Packet": {
				Name: "Packet",
				Fields: []codec.Field{
					{Name: "seq", Number: 1, Type: "UINT64"},
					{Name: "ping_req", Number: 2, Type: "message", TypeName: ".echo.PingReq", Oneof: "body"},
					{Name: "ping_ans", Number: 3, Type: "message", TypeName: ".echo.PingAns", Oneof: "body"},
				},
				Oneofs: map[string][]string{"body": {"ping_req", "ping_ans"}},
			},
			"PingReq": {Name: "PingReq", Fields: []codec.Field{{Name: "msg", Number: 2, Type: "STRING"}}},
			"PingAns": {Name: "PingAns", Fields: []codec.Field{{Name: "msg", Number: 2, Type: "STRING"}}},
			"KickReq": {Name: "KickReq", Fields: []codec.Field{{Name: "reason", Number: 2, Type: "STRING"}}},
		},
	}
}

// emit 运行指定发射器。
func emit(t *testing.T, e emitter.Emitter, p *ir.Project) map[string]string {
	t.Helper()
	files, err := e.Emit(p)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, f := range files {
		out[f.Path] = string(f.Content)
	}
	return out
}

// assertParses 断言产物是合法 Go。
func assertParses(t *testing.T, path, src string) {
	t.Helper()
	if !strings.HasSuffix(path, ".go") {
		return
	}
	if _, err := parser.ParseFile(token.NewFileSet(), path, src, parser.AllErrors); err != nil {
		t.Fatalf("%s 语法非法: %v\n%s", path, err, src)
	}
}

// TestCodecAssembly 验证三种 codec 的装配选择。
func TestCodecAssembly(t *testing.T) {
	cases := []struct {
		codec string
		want  []string
	}{
		{"cmd16", []string{`wirerFor("tcp", "cmd16")`, `framerFor("cmd16")`, `pnet.LengthPrefixWirer{}`, `pframe.CmdPrefixFramer{}`}},
		{"cmd32", []string{`wirerFor("tcp", "cmd32")`, `pnet.LengthPrefix32Wirer{}`, `pframe.FixedHeaderFramer{}`}},
		{"envelope", []string{`framerFor("envelope")`, `pframe.WholeBodyFramer{}`, `Envelope:  EnvelopeCodec()`}},
	}
	for _, c := range cases {
		t.Run(c.codec, func(t *testing.T) {
			s := svc(ir.RoleServer, c.codec)
			s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
			if c.codec == "envelope" {
				// envelope 需要信封消息名才能生成 codec。
				s.Codec.Options = map[string]any{"msg": "Packet"}
			}
			p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
			files := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
			run := files["app/boot/echo_server/run.go"]
			if run == "" {
				t.Fatal("缺少 run.go")
			}
			assertParses(t, "run.go", run)
			for _, want := range c.want {
				if !strings.Contains(run, want) {
					t.Fatalf("%s 的 run.go 缺少 %q", c.codec, want)
				}
			}
		})
	}
}

// TestUnarySignature 验证单向通知生成无返回值签名。
func TestUnarySignature(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Kick", ir.RoleClient, true, 0x02, 0)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	descs := map[string]*codec.ProtoDesc{"echo": desc()}

	skel := emit(t, emitter.SkeletonEmitter{Descs: descs}, p)
	handlers := skel["services/echo_server/handler/z_handler.go"]
	assertParses(t, "z_handler.go", handlers)
	if !strings.Contains(handlers, "h.Kick(ctx, m.(*pb.KickReq))") {
		t.Fatalf("单向应直接返回 error:\n%s", handlers)
	}
	if strings.Contains(handlers, "*pb.KickAns") {
		t.Fatal("单向不应出现应答类型")
	}

	h := skel["services/echo_server/handler/kick.go"]
	assertParses(t, "kick.go", h)
	if !strings.Contains(h, "func (h *Handler) Kick(ctx context.Context, req *pb.KickReq) error") {
		t.Fatalf("handler 单向签名错误:\n%s", h)
	}
}

// TestHandlerHasNoProtocolDetails 验证 services/handler.go 不含命令号与类型断言。
func TestHandlerHasNoProtocolDetails(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	skel := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	handler := skel["services/echo_server/handler.go"]
	for _, forbidden := range []string{"0x", "interaction.Context", "c.Req.(*pb.", "map[uint32]"} {
		if strings.Contains(handler, forbidden) {
			t.Fatalf("services/handler.go 不得包含 %q:\n%s", forbidden, handler)
		}
	}
}

// TestBootHasDispatch 验证 boot 里有强类型接口与分发胶水。
func TestBootHasDispatch(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	skel := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	h := skel["services/echo_server/handler/z_handler.go"]
	for _, want := range []string{"interaction.NewHandlers", "Cmd: pb.CmdPing", "New: func() proto.Message { return &pb.PingReq{} }", "h.Ping(ctx, m.(*pb.PingReq))"} {
		if !strings.Contains(h, want) {
			t.Fatalf("z_handler.go 缺少 %q:\n%s", want, h)
		}
	}
}

// TestBindGlue 验证 bind 生成身份提取胶水。
func TestBindGlue(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	r := route("Ping", ir.RoleClient, false, 0x01, 0x81)
	r.Bind = "msg"
	s.Routes = []ir.Route{r}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	bind := boot["app/boot/echo_server/bind.go"]
	if bind == "" {
		t.Fatal("声明 bind 后应生成 bind.go")
	}
	assertParses(t, "bind.go", bind)
	for _, want := range []string{"const LoginCmd uint32 = 0x01", "func LoginKey(m proto.Message) string"} {
		if !strings.Contains(bind, want) {
			t.Fatalf("bind.go 缺少 %q:\n%s", want, bind)
		}
	}
	if !strings.Contains(boot["app/boot/echo_server/run.go"], "LoginKey:  LoginKey") {
		t.Fatal("run.go 应注入 LoginKey")
	}
}

// TestIntervalOnlyOnInitiator 验证 interval 只在发起端生成任务。
func TestIntervalOnlyOnInitiator(t *testing.T) {
	cli := svc(ir.RoleClient, "cmd16")
	r := route("Ping", ir.RoleClient, false, 0x01, 0x81)
	r.Kind = ir.KindPeriodic
	r.Interval = 2 * time.Second
	cli.Routes = []ir.Route{r}

	srv := svc(ir.RoleServer, "cmd16")
	srv.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{cli, srv}, Protos: []string{"/p/echo.proto"}}
	skel := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	// 任务声明收敛到 z_tasks.go：只有发起端有周期任务。
	if !strings.Contains(skel["services/echo_client/handler/z_tasks.go"], "NewTask(TaskPing") {
		t.Fatal("发起端应生成周期任务")
	}
	if strings.Contains(skel["services/echo_server/handler/z_tasks.go"], "NewTask(") {
		t.Fatal("接收端不应生成周期任务")
	}
}

// TestFacadeNoServicesImport 验证 app/service 不 import services，且 memCache 有锁。
func TestFacadeNoServicesImport(t *testing.T) {
	p := &ir.Project{
		Module:   "example.com/demo",
		Services: []ir.Service{svc(ir.RoleServer, "cmd16")},
		Facades: []ir.Facade{{
			Service: "echo_server", Type: "API",
			Methods: []ir.Method{
				{Name: "Notify", Params: "id string", Results: ""},
				{Name: "Version", Params: "", Results: "string"},
			},
		}},
	}
	files := emit(t, emitter.FacadeEmitter{}, p)

	// app/service 只保留进程级日志：cache/db 已改为按服务装配，
	// 生成器不再在这里伪造内存实现。
	base := files["app/service/base.go"]
	assertParses(t, "base.go", base)
	if !strings.Contains(base, "var Log *slog.Logger") {
		t.Fatalf("base.go 应保留进程级日志:\n%s", base)
	}
	for _, forbidden := range []string{"memCache", "noopDB", "CacheAPI", "DBAPI"} {
		if strings.Contains(base, forbidden) {
			t.Fatalf("app/service 不得再伪造 %q（应由各服务装配）:\n%s", forbidden, base)
		}
	}

	global := files["app/service/global.go"]
	assertParses(t, "global.go", global)
	// 只检查 import 块（注释里会出现 services/* 字样）。
	if f, err := parser.ParseFile(token.NewFileSet(), "global.go", global, parser.ImportsOnly); err == nil {
		for _, imp := range f.Imports {
			if strings.Contains(imp.Path.Value, "/services/") {
				t.Fatalf("app/service 不得 import services: %s", imp.Path.Value)
			}
		}
	} else {
		t.Fatalf("global.go 解析失败: %v", err)
	}
	// 无返回值方法必须出现在接口里。
	if !strings.Contains(global, "Notify(id string)") {
		t.Fatalf("无返回值方法应进入接口:\n%s", global)
	}
}

// TestCreateIfMissingPolicy 验证手写骨架的策略标记。
func TestCreateIfMissingPolicy(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	files, err := emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}.Emit(p)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("应产出骨架文件")
	}
	for _, f := range files {
		// 纯生成物（无用户内容）：每次覆盖，保证路由/身份方法能推给已有工程。
		// handler.go 例外：它是业务自己的类型，可以加字段，只首次生成。
		generated := strings.HasSuffix(f.Path, "/handler/z_handler.go") ||
			strings.HasSuffix(f.Path, "/handler/z_tasks.go") ||
			strings.HasSuffix(f.Path, "/handler/z_session.go") ||
			strings.HasSuffix(f.Path, "/store/store.go") ||
			strings.Contains(f.Path, "/model/")
		if generated {
			if f.Policy != emitter.Overwrite {
				t.Fatalf("%s 的策略应为 Overwrite（注册表须随路由更新），实际 %v", f.Path, f.Policy)
			}
			continue
		}
		if f.Policy != emitter.CreateIfMissing {
			t.Fatalf("%s 的策略应为 CreateIfMissing（手写代码不可覆盖），实际 %v", f.Path, f.Policy)
		}
	}

	// 生成物必须是 Overwrite。
	boot, err := emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}.Emit(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range boot {
		if f.Policy != emitter.Overwrite {
			t.Fatalf("%s 的策略应为 Overwrite，实际 %v", f.Path, f.Policy)
		}
	}
}

// TestTransportPerEnd 锁定 R4：同一 proto 的两端各自使用契约声明的传输。
//
// 历史缺陷：旧 pickTransport 只取「第一个配置了 transport 的端」，
// 两端被压成同一个值，且胜出方取决于文件名字典序。
func TestTransportPerEnd(t *testing.T) {
	srv := svc(ir.RoleServer, "cmd16")
	srv.Scheme = "tcp"
	srv.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}

	cli := svc(ir.RoleClient, "cmd16")
	cli.Scheme = "udp"
	cli.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}

	p := &ir.Project{
		Module:   "example.com/demo",
		Services: []ir.Service{srv, cli},
		Protos:   []string{"/p/echo.proto"},
	}
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	srvRun, cliRun := boot["app/boot/echo_server/run.go"], boot["app/boot/echo_client/run.go"]
	if !strings.Contains(srvRun, `transportFor("tcp")`) || !strings.Contains(srvRun, `wirerFor("tcp", "cmd16")`) {
		t.Fatalf("server 应使用 tcp:\n%s", srvRun)
	}
	if !strings.Contains(cliRun, `transportFor("udp")`) || !strings.Contains(cliRun, `wirerFor("udp", "cmd16")`) {
		t.Fatalf("client 应使用 udp，不得被 server 覆盖:\n%s", cliRun)
	}
	// UDP 必须走一报文一帧，不能套长度前缀。
	if !strings.Contains(cliRun, "UnsizedDatagramWirer") {
		t.Fatalf("UDP 应使用 UnsizedDatagramWirer:\n%s", cliRun)
	}
}

// TestPublicAPI 验证 public 路由生成对外 API：api.go 委托到业务方法，p 暴露同名接口。
func TestPublicAPI(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	ping := route("Ping", ir.RoleClient, false, 0x01, 0x81)
	ping.Public = true
	order := route("Order", ir.RoleClient, false, 0x02, 0x82)
	order.Public = true
	s.Routes = []ir.Route{ping, order}

	p := &ir.Project{
		Module:   "example.com/demo",
		Services: []ir.Service{s},
		Protos:   []string{"/p/echo.proto"},
		Facades:  []ir.Facade{{Service: s.Name}},
	}
	descs := map[string]*codec.ProtoDesc{"echo": desc()}
	skel := emit(t, emitter.SkeletonEmitter{Descs: descs}, p)

	api := skel["services/echo_server/api.go"]
	assertParses(t, "api.go", api)
	for _, want := range []string{
		"func (a *API) Ping(ctx context.Context, req *pb.PingReq) (*pb.PingAns, error)",
		"a.h.Ping(ctx, req)",
		"a.h.Order(",
	} {
		if !strings.Contains(api, want) {
			t.Fatalf("api.go 缺少 %q:\n%s", want, api)
		}
	}

	// 没有 public 路由的路由不生成 API 方法。
	if strings.Contains(api, "Kick(") {
		t.Fatal("非 public 路由不应出现在 api.go")
	}

	// p 的接口来自 api.go 的 AST 扫描：把扫描结果塞进 Project 再发射。
	p.Facades = []ir.Facade{{Service: s.Name, Methods: []ir.Method{
		{Name: "Ping", Params: "ctx context.Context, req *pb.PingReq", Results: "*pb.PingAns, error"},
	}}}
	pg := emit(t, emitter.FacadeEmitter{}, p)
	if !strings.Contains(pg["app/service/global.go"], "Ping(ctx context.Context, req *pbEcho.PingReq) (*pbEcho.PingAns, error)") {
		t.Fatalf("app/service 应暴露 public 方法:\n%s", pg["app/service/global.go"])
	}
}

// TestProjectReadme 验证生成的 README 遵守「先怎么跑、再改哪里」的优先级。
func TestProjectReadme(t *testing.T) {
	srv := svc(ir.RoleServer, "cmd16")
	srv.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	cli := svc(ir.RoleClient, "cmd16")
	cli.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{srv, cli}, Protos: []string{"/p/echo.proto"}}

	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	md, ok := files["README.md"]
	if !ok {
		t.Fatal("应生成 README.md")
	}
	text := string(md)

	// 首屏必须先是定位与快速启动，而不是架构原理。
	order := []string{"# demo", "## 快速启动", "## 开发指南", "## 核心配置", "## 运维与观测", "## 延伸阅读"}
	last := -1
	for _, h := range order {
		i := strings.Index(text, h)
		if i < 0 {
			t.Fatalf("README 缺少 %q", h)
		}
		if i < last {
			t.Fatalf("README 章节顺序不对：%q 出现在 %q 之前", h, order)
		}
		last = i
	}
	// 目录树/分层原理不应出现在正文前半段。
	firstH2 := strings.Index(text, "## 快速启动")
	if strings.Contains(text[:firstH2], "分层") || strings.Contains(text[:firstH2], "app/pb") {
		t.Fatal("首屏不应堆砌分层说明或完整目录树")
	}
	// 必须点到「改哪里」与业务示例。
	for _, want := range []string{"services/echo_server/handler/", "prism gen", "go run ."} {
		if !strings.Contains(text, want) {
			t.Fatalf("README 缺少 %q", want)
		}
	}
}

// TestKindsGenerateBusinessShapes 锁定四种 kind 的生成结果。
func TestKindsGenerateBusinessShapes(t *testing.T) {
	cli := svc(ir.RoleClient, "cmd16")
	cli.Routes = []ir.Route{
		{Name: "Login", From: ir.RoleClient, Req: "LoginReq", Resp: "LoginAns", Kind: ir.KindOnce, Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true},
		{Name: "Ping", From: ir.RoleClient, Req: "PingReq", Resp: "PingAns", Kind: ir.KindPeriodic, Interval: 4 * time.Second, Cmd: 0x02, HasCmd: true, RespCmd: 0x82, HasResp: true},
	}
	cli.Tasks = []ir.LocalTask{{Name: "CleanCache", Interval: 10 * time.Minute}}

	srv := svc(ir.RoleServer, "cmd16")
	srv.Routes = []ir.Route{
		{Name: "Login", From: ir.RoleClient, Req: "LoginReq", Resp: "LoginAns", Kind: ir.KindHandle, Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true},
		{Name: "Kick", From: ir.RoleClient, Req: "KickReq", Kind: ir.KindNotify, Cmd: 0x03, HasCmd: true},
	}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{cli, srv}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	want := map[string]string{
		"services/echo_client/handler/login.go":       "func (h *Handler) Login(ctx context.Context) error",
		"services/echo_client/handler/ping.go":        "func (h *Handler) Ping(ctx context.Context) error",
		"services/echo_client/handler/clean_cache.go": "func (h *Handler) CleanCache(ctx context.Context) error",
		"services/echo_server/handler/login.go":       "func (h *Handler) Login(ctx context.Context, req *pb.LoginReq) (*pb.LoginAns, error)",
		"services/echo_server/handler/kick.go":        "func (h *Handler) Kick(ctx context.Context, req *pb.KickReq) error",
		"services/echo_client/handler/z_tasks.go":     "NewTask(TaskPing",
		"services/echo_client/handler/z_timer.go":     "case TaskPing:",
		"services/echo_client/handler/handler.go":     "func (h *Handler) SetTimer(task string, d time.Duration) error",
		"services/echo_server/handler/z_session.go":   "func (s *Session) Send(ctx context.Context, clientID string, cmd uint32",
	}
	for path, want := range want {
		src, ok := files[path]
		if !ok {
			t.Fatalf("缺少 %s", path)
		}
		assertParses(t, path, src)
		if !strings.Contains(src, want) {
			t.Fatalf("%s 缺少 %q:\n%s", path, want, src)
		}
	}

	// 钩子与 injection 通道必须彻底消失。
	for _, f := range []string{"on_login.go", "on_start.go", "on_reply.go", "wire.go"} {
		if _, ok := files["services/echo_client/handler/"+f]; ok {
			t.Fatalf("钩子文件 %s 不应再生成", f)
		}
	}
	for path := range files {
		if strings.Contains(path, "/handler/internal/") {
			t.Fatalf("internal 自起子服务骨架不应再生成：%s", path)
		}
		if strings.Contains(path, "/reqctx/") {
			t.Fatalf("reqctx 包不应再生成：%s", path)
		}
	}
}

// TestLoginFailureRetries 锁定「首次登录失败」的处理：有重连就交给重连循环，
// 没有重连则直接失败退出。
func TestLoginFailureRetries(t *testing.T) {
	base := func(reconnect time.Duration) ir.Service {
		s := svc(ir.RoleClient, "cmd16")
		s.Reconnect = reconnect
		s.Routes = []ir.Route{
			{Name: "Login", From: ir.RoleClient, Req: "LoginReq", Resp: "LoginAns", Kind: ir.KindOnce, Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true},
		}
		return s
	}
	p := &ir.Project{Module: "example.com/demo", Protos: []string{"/p/echo.proto"}}

	withRetry := base(2 * time.Second)
	p.Services = []ir.Service{withRetry}
	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run := boot["app/boot/echo_client/run.go"]
	if !strings.Contains(run, "login failed, wait for reconnect") || !strings.Contains(run, "rt.Invalidate(ctx)") {
		t.Fatalf("有 reconnect 时登录失败应交给重连循环：\n%s", run)
	}

	noRetry := base(0)
	p.Services = []ir.Service{noRetry}
	boot = emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	run = boot["app/boot/echo_client/run.go"]
	if strings.Contains(run, "login failed, wait for reconnect") {
		t.Fatalf("没有 reconnect 时不应静默重试：\n%s", run)
	}
	if !strings.Contains(run, `run once tasks echo_client`) {
		t.Fatalf("没有 reconnect 时登录失败应直接报错：\n%s", run)
	}
}

// TestSessionSelfReference 锁定 Handler.New 必须把 Session 回指到 handler。
//
// 曾出现的缺陷：`Session: &Session{}` 让 h.Session.Send 解引用 nil，
// 编译期发现不了，只有真跑起来才炸。
func TestSessionSelfReference(t *testing.T) {
	s := svc(ir.RoleClient, "cmd16")
	s.Routes = []ir.Route{
		{Name: "Ping", From: ir.RoleClient, Req: "PingReq", Resp: "PingAns", Kind: ir.KindPeriodic, Interval: time.Second, Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true},
	}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	h := files["services/echo_client/handler/handler.go"]
	if strings.Contains(h, "&Session{}") {
		t.Fatalf("Handler.New 不能构造不回指的 Session：\n%s", h)
	}
	if !strings.Contains(h, "h.Session = &Session{h: h}") {
		t.Fatalf("Handler.New 必须把 Session 回指到 handler：\n%s", h)
	}
}

// TestEmitKind 验证 kind = emit：生成发送方法、不注册调度，且可 public 暴露。
func TestEmitKind(t *testing.T) {
	s := svc(ir.RoleClient, "cmd16")
	notify := route("OtaTaskNotify", ir.RoleClient, false, 0x22, 0xA2)
	notify.Kind = ir.KindEmit
	notify.Public = true
	s.Routes = []ir.Route{notify}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	h := files["services/echo_client/handler/ota_task_notify.go"]
	if h == "" {
		t.Fatal("emit 路由应生成方法文件")
	}
	if !strings.Contains(h, "func (h *Handler) OtaTaskNotify(ctx context.Context, req *pb.OtaTaskNotifyReq) (*pb.OtaTaskNotifyAns, error)") {
		t.Fatalf("emit 方法签名不对：\n%s", h)
	}

	// 不注册任何调度。
	tasks := files["services/echo_client/handler/z_tasks.go"]
	if strings.Contains(tasks, "NewTask(TaskOtaTaskNotify") {
		t.Fatalf("emit 不应注册周期任务：\n%s", tasks)
	}
	if strings.Contains(tasks, "h.OtaTaskNotify(") {
		t.Fatalf("emit 不应进入 Once/Tasks：\n%s", tasks)
	}

	// public 暴露到 api.go。
	api := files["services/echo_client/api.go"]
	if !strings.Contains(api, "func (a *API) OtaTaskNotify(") {
		t.Fatalf("emit + public 应生成门面方法：\n%s", api)
	}
}

// TestFacadeSeesGeneratedAPI 锁定：有 public 路由时，门面接口来自本次生成的内容，
// 不能因为磁盘上已有旧 api.go 就少一个方法（曾出现 p 里只剩 var ()）。
func TestFacadeSeesGeneratedAPI(t *testing.T) {
	// 见 internal/gen/c2c_test.go 的 TestC2C_PublicFacadeStable；
	// 这里只做生成侧的静态约束：api.go 必须是 Overwrite 策略。
	s := svc(ir.RoleClient, "cmd16")
	r := route("ChargingStatePull", ir.RoleClient, false, 0x31, 0xB1)
	r.Kind = ir.KindEmit
	r.Public = true
	s.Routes = []ir.Route{r}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	files, err := emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}.Emit(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		if strings.HasSuffix(f.Path, "/api.go") && f.Policy != emitter.Overwrite {
			t.Fatalf("有 public 路由时 api.go 必须覆盖生成：%v", f.Policy)
		}
	}
}
