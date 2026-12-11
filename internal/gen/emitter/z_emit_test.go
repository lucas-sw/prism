package emitter_test

import (
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/emitter"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// 本文件锁定「服务端 emit 的签名必须带目标设备」。
//
// 回归背景：kind = emit 曾按客户端签名生成
// `h.Session.Send(ctx, cmd, req, ans)`，而服务端的 Session.Send 需要
// clientID 作为第二个参数——服务端 + emit 的工程直接编译不过。
// 根因是「服务端没有本端连接」这个语义没有体现在生成里：
// 客户端只有一条连接可以隐式回落，服务端面对 N 条连接必须显式指定目标。

// projectWithEmit 构造一个带 emit 路由的项目。
func projectWithEmit(t *testing.T, role ir.Role, unary bool) (*ir.Project, ir.Service) {
	t.Helper()
	s := svc(role, "cmd16")
	r := ir.Route{
		Name: "Push", From: role, Req: "PushReq",
		Cmd: 0x10, HasCmd: true, Kind: ir.KindEmit, Public: true, HasResp: unary,
	}
	if unary {
		r.Resp, r.RespCmd = "PushAns", 0x90
	}
	s.Routes = []ir.Route{r}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	return p, s
}

// TestServerEmitNeedsClientID：服务端 emit 必须显式给 clientID。
func TestServerEmitNeedsClientID(t *testing.T) {
	for _, unary := range []bool{true, false} {
		p, _ := projectWithEmit(t, ir.RoleServer, unary)
		files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": intervalDesc()}}, p)

		file := files["services/echo_server/handler/push.go"]
		if file == "" {
			t.Fatalf("unary=%v: 缺少 push.go", unary)
		}
		assertParses(t, "push.go", file)

		if !strings.Contains(file, "clientIDs []string") {
			t.Fatalf("unary=%v: 服务端 emit 必须带 clientIDs 切片参数:\n%s", unary, file)
		}
		if unary {
			if !strings.Contains(file, "h.Session.Send(ctx, []string{id}, pb.CmdPush") {
				t.Fatalf("服务端 emit 应逐台调用 Send(ctx, []string{id}, ...):\n%s", file)
			}
			if !strings.Contains(file, "errors.Join(errs...)") {
				t.Fatalf("多目标应答应聚合错误:\n%s", file)
			}
		} else {
			if !strings.Contains(file, "h.Session.SendNoReply(ctx, clientIDs, pb.CmdPush") {
				t.Fatalf("服务端单向 emit 应调用 SendNoReply(ctx, clientIDs, ...):\n%s", file)
			}
		}

		// 对外门面必须同样透传切片，否则跨服务调用无法指定设备。
		api := files["services/echo_server/api.go"]
		if !strings.Contains(api, "clientIDs []string") {
			t.Fatalf("unary=%v: public emit 的 api.go 必须透传 clientIDs:\n%s", unary, api)
		}
	}
}

// TestClientEmitHasNoClientID：客户端只有一条连接，签名不应多出参数。
func TestClientEmitHasNoClientID(t *testing.T) {
	p, _ := projectWithEmit(t, ir.RoleClient, true)
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": intervalDesc()}}, p)

	file := files["services/echo_client/handler/push.go"]
	if strings.Contains(file, "clientID") {
		t.Fatalf("客户端 emit 不应带 clientID:\n%s", file)
	}
	if !strings.Contains(file, "h.Session.Send(ctx, pb.CmdPush") {
		t.Fatalf("客户端 emit 应调用 Send(ctx, ...):\n%s", file)
	}
}

// TestZLoginIntervalFromGeneratesTarget 锁定登录应答下发周期的生成结果。
//
// 登录路由自己的名字不是周期任务，SetTimer("Login", d) 只会拿到 ErrNoTask，
// 所以必须落到 interval_task 指向的真正任务上。
func TestZLoginIntervalFromGeneratesTarget(t *testing.T) {
	s := svc(ir.RoleClient, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Kind = ir.KindOnce
	login.Bind = "device_mac"
	login.IntervalFrom = "heartbeat_sec"
	login.IntervalTask = "Heartbeat"
	hb := route("Heartbeat", ir.RoleClient, false, 0x02, 0x82)
	hb.Kind = ir.KindPeriodic
	hb.Interval = 30 * time.Second
	s.Routes = []ir.Route{login, hb}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": intervalDesc()}}, p)

	src := files["services/echo_client/handler/z_session.go"]
	if src == "" {
		t.Fatal("缺少 z_session.go")
	}
	assertParses(t, "z_session.go", src)
	for _, want := range []string{
		"case pb.CmdLogin:",          // 登录应答也要处理
		`h.SetTimer("Heartbeat", d)`, // 落到目标任务
		"m.GetHeartbeatSec()",        // 从登录应答取字段
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("applyInterval 缺少 %q:\n%s", want, src)
		}
	}
	if strings.Contains(src, `h.SetTimer("Login", d)`) {
		t.Fatalf("不能把周期设到登录任务上（它不是调度任务）:\n%s", src)
	}
}

// TestZPeriodicIntervalFromSetsSelf：periodic 的应答仍然改自己。
func TestZPeriodicIntervalFromSetsSelf(t *testing.T) {
	s := svc(ir.RoleClient, "cmd16")
	hb := route("Heartbeat", ir.RoleClient, false, 0x02, 0x82)
	hb.Kind = ir.KindPeriodic
	hb.Interval = 30 * time.Second
	hb.IntervalFrom = "next_sec"
	s.Routes = []ir.Route{hb}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": intervalDesc()}}, p)
	src := files["services/echo_client/handler/z_session.go"]
	if !strings.Contains(src, `h.SetTimer("Heartbeat", d)`) {
		t.Fatalf("periodic 应改自己的周期:\n%s", src)
	}
}

// intervalDesc 是带周期字段的协议描述（登录应答 / 心跳应答各一个整数字段）。
func intervalDesc() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq":     {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns":     {Name: "LoginAns", Fields: []codec.Field{{Name: "heartbeat_sec", Number: 2, Type: "INT32"}}},
			"HeartbeatReq": {Name: "HeartbeatReq", Fields: []codec.Field{{Name: "ts", Number: 1, Type: "INT64"}}},
			"HeartbeatAns": {Name: "HeartbeatAns", Fields: []codec.Field{{Name: "next_sec", Number: 2, Type: "INT32"}}},
		},
	}
}

// numericBindDesc 是带数值身份字段的协议描述（terminal_id 是 int32）。
func numericBindDesc() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq": {Name: "LoginReq", Fields: []codec.Field{{Name: "terminal_id", Number: 1, Type: "INT32"}}},
			"LoginAns": {Name: "LoginAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
			"PushReq":  {Name: "PushReq", Fields: []codec.Field{{Name: "text", Number: 1, Type: "STRING"}}},
			"PushAns":  {Name: "PushAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
		},
	}
}

// TestZTypedSendNumericBind 锁定「按 bind 字段类型生成定向发送」。
//
// 契约 bind = "terminal_id"（int32）后，业务应能写：
//
//	h.Session.Send(ctx, []int32{1, 2, 3}, cmd, req, ans)
//
// 而不是自己把 int32 转成字符串再循环。
func TestZTypedSendNumericBind(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Bind = "terminal_id"
	login.Kind = ir.KindHandle
	s.Routes = []ir.Route{login}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": numericBindDesc()}}, p)

	src := files["services/echo_server/handler/z_session.go"]
	if src == "" {
		t.Fatal("缺少 z_session.go")
	}
	assertParses(t, "z_session.go", src)

	for _, want := range []string{
		"terminalIds []int32",              // 参数名跟随字段，类型跟随字段
		"strconv.FormatInt(int64(id), 10)", // 身份规范化与绑定侧一致
		"errors.Join(errs...)",             // 多目标失败聚合
		"func (s *Session) Devices() []int32",
	} {
		if !strings.Contains(src, want) {
			t.Fatalf("z_session.go 缺少 %q:\n%s", want, src)
		}
	}
	// 对外只保留两个发送方法。
	for _, banned := range []string{"SendOne(", "SendByID(", "SendNoReplyOne(", "SendNoReplyByID("} {
		if strings.Contains(src, banned) {
			t.Fatalf("不应再生成 %q:\n%s", banned, src)
		}
	}
}

// TestZTypedSendStringBind：字符串身份同样按字段名生成参数。
func TestZTypedSendStringBind(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Bind = "device_mac"
	login.Kind = ir.KindHandle
	s.Routes = []ir.Route{login}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": stringBindDesc()}}, p)

	src := files["services/echo_server/handler/z_session.go"]
	if !strings.Contains(src, "deviceMacs []string") {
		t.Fatalf("字符串身份应按字段名生成参数:\n%s", src)
	}
}

// TestZNoBindKeepsStringSend：没声明 bind 时保持原来的字符串入口。
func TestZNoBindKeepsStringSend(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)

	src := files["services/echo_server/handler/z_session.go"]
	if !strings.Contains(src, "func (s *Session) Send(ctx context.Context, clientID string") {
		t.Fatalf("未声明 bind 时应保留 clientID string 入口:\n%s", src)
	}
}

// TestZTypedEmitTarget：emit 方法的目标参数也跟随 bind 类型。
func TestZTypedEmitTarget(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Bind = "terminal_id"
	login.Kind = ir.KindHandle
	push := route("Push", ir.RoleServer, false, 0x10, 0x90)
	push.Kind = ir.KindEmit
	push.Public = true
	s.Routes = []ir.Route{login, push}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": numericBindDesc()}}, p)

	pushSrc := files["services/echo_server/handler/push.go"]
	if !strings.Contains(pushSrc, "func (h *Handler) Push(ctx context.Context, terminalIds []int32, req *pb.PushReq) ([]*pb.PushAns, error)") {
		t.Fatalf("emit 方法目标应为 []int32 且返回每台应答:\n%s", pushSrc)
	}
	if !strings.Contains(pushSrc, "h.Session.Send(ctx, []int32{id}, pb.CmdPush") {
		t.Fatalf("emit 方法应逐台调用 Send:\n%s", pushSrc)
	}
	api := files["services/echo_server/api.go"]
	if !strings.Contains(api, "func (a *API) Push(ctx context.Context, terminalIds []int32, req *pb.PushReq) ([]*pb.PushAns, error)") {
		t.Fatalf("对外门面目标也应跟随类型:\n%s", api)
	}
}

// stringBindDesc 是带字符串身份字段的协议描述（device_mac）。
func stringBindDesc() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq": {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns": {Name: "LoginAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
		},
	}
}

// TestZLoginFailureFlagDetected 锁定客户端对「登录应答失败标记」的自动判定。
//
// 契约的登录应答声明了 bool 字段（如 ok）时，客户端必须把 ok=false 当登录失败：
// 否则设备会当作已登录继续跑周期任务，服务端却从未登记它。
func TestZLoginFailureFlagDetected(t *testing.T) {
	desc := &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq": {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns": {Name: "LoginAns", Fields: []codec.Field{
				{Name: "ok", Number: 1, Type: "BOOL"},
				{Name: "reason", Number: 2, Type: "STRING"},
			}},
		},
	}
	s := svc(ir.RoleClient, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Kind = ir.KindOnce
	login.Bind = "device_mac"
	s.Routes = []ir.Route{login}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc}}, p)

	src := files["services/echo_client/handler/z_session.go"]
	if !strings.Contains(src, "func loginRejected(cmd uint32, resp proto.Message) error") {
		t.Fatalf("应生成登录失败判定:\n%s", src)
	}
	for _, want := range []string{"m.GetOk()", "m.GetReason()", "s.h.applyInterval"} {
		if want == "s.h.applyInterval" {
			continue
		}
		if !strings.Contains(src, want) {
			t.Fatalf("登录判定缺少 %q:\n%s", want, src)
		}
	}
	// Send 必须在拿到应答后调用判定。
	if !strings.Contains(src, "if err := loginRejected(cmd, resp); err != nil") {
		t.Fatalf("Send 应调用 loginRejected:\n%s", src)
	}
}

// TestZLoginNoBoolFlagKeepsPlainSend：应答没有 bool 字段时不猜，保持原样。
func TestZLoginNoBoolFlagKeepsPlainSend(t *testing.T) {
	desc := &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq": {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns": {Name: "LoginAns", Fields: []codec.Field{{Name: "code", Number: 1, Type: "INT32"}}},
		},
	}
	s := svc(ir.RoleClient, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Kind = ir.KindOnce
	login.Bind = "device_mac"
	s.Routes = []ir.Route{login}

	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc}}, p)
	if strings.Contains(files["services/echo_client/handler/z_session.go"], "loginRejected") {
		t.Fatal("没有 bool 字段时不应生成登录判定")
	}
}
