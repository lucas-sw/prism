package ir

import (
	"strings"
	"testing"
)

// 本文件锁定 bind 的两条职责（缺一条就是静默故障）：
//
//  1. 标记登录帧 + 身份字段 → 服务端据此登记身份、支持定向发送；
//  2. 告诉会话层「连接建立后第一件事是登录」→ 客户端侧必须是 once，
//     且排在其它一次性任务之前。
//
// 命名 z_ 前缀沿用生成物约定：这些是框架内置语义，业务不需要改。

// bindService 构造一个带登录路由的服务。
func bindService(role Role, kind Kind) Service {
	return Service{
		Name: "svc_" + string(role),
		Role: role,
		Routes: []Route{{
			Name: "Login", From: RoleClient, Req: "LoginReq", Resp: "LoginAns",
			Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true,
			Bind: "device_mac", Kind: kind,
		}},
	}
}

// TestZBindClientInfersOnce：客户端只写 bind、不写 kind 时必须推导为 once。
//
// 回归背景：漏写 kind 时路由被推成入站 handle，既不生成登录方法、
// Once() 也返回 nil，登录永远不发，而 prism generate 与 go build 全部成功。
func TestZBindClientInfersOnce(t *testing.T) {
	svc := bindService(RoleClient, KindNone)
	if err := checkBindRules("t.toml", &svc); err != nil {
		t.Fatalf("客户端 bind 应自动推导为 once: %v", err)
	}
	if got := svc.Routes[0].Kind; got != KindOnce {
		t.Fatalf("bind 路由的 kind 应推导为 once，实际 %q", got)
	}
	if k := svc.Routes[0].EffectiveKind(RoleClient); k != KindOnce {
		t.Fatalf("生效形态应为 once，实际 %q", k)
	}
}

// TestZBindClientRejectsOtherKinds：显式写别的 kind 必须报错，不能猜。
func TestZBindClientRejectsOtherKinds(t *testing.T) {
	for _, k := range []Kind{KindHandle, KindNotify, KindPeriodic, KindEmit} {
		svc := bindService(RoleClient, k)
		err := checkBindRules("t.toml", &svc)
		if err == nil {
			t.Fatalf("kind = %q 应被拒绝", k)
		}
		if !strings.Contains(err.Error(), "once") {
			t.Fatalf("错误应提示只能写 once，实际: %v", err)
		}
	}
}

// TestZBindRequiresResp：登录帧必须有应答，否则客户端不知道成败。
func TestZBindRequiresResp(t *testing.T) {
	svc := bindService(RoleServer, KindNotify)
	svc.Routes[0].Resp = ""
	svc.Routes[0].HasResp = false
	err := checkBindRules("t.toml", &svc)
	if err == nil {
		t.Fatal("登录没有 resp 应被拒绝")
	}
	if !strings.Contains(err.Error(), "没有 resp") {
		t.Fatalf("错误信息应说明缺少 resp，实际: %v", err)
	}
}

// TestZBindUnique：多条 bind 无法判断哪一帧是登录，必须报错。
func TestZBindUnique(t *testing.T) {
	svc := bindService(RoleServer, KindHandle)
	svc.Routes = append(svc.Routes, Route{
		Name: "Second", From: RoleClient, Req: "SecondReq", Resp: "SecondAns",
		Cmd: 0x02, HasCmd: true, RespCmd: 0x82, HasResp: true,
		Bind: "other_id", Kind: KindHandle,
	})
	err := checkBindRules("t.toml", &svc)
	if err == nil {
		t.Fatal("多条 bind 应被拒绝")
	}
	if !strings.Contains(err.Error(), "一个服务只能有一帧登录") {
		t.Fatalf("错误信息应说明原因，实际: %v", err)
	}
}

// TestZOnceRoutesLoginFirst：无论契约里登录写在第几行，Once 都必须先跑登录。
func TestZOnceRoutesLoginFirst(t *testing.T) {
	svc := Service{
		Name: "c", Role: RoleClient,
		Routes: []Route{
			{Name: "Sync", From: RoleClient, Cmd: 0x03, Kind: KindOnce},
			{Name: "Login", From: RoleClient, Cmd: 0x01, Bind: "device_mac", Kind: KindOnce},
		},
	}
	got := svc.OnceRoutes()
	if len(got) != 2 {
		t.Fatalf("应有 2 个一次性任务，实际 %d", len(got))
	}
	if got[0].Name != "Login" {
		t.Fatalf("登录必须排在第一位，实际顺序 %v", []string{got[0].Name, got[1].Name})
	}
}

// TestZBindRouteOnServerIsHandle：服务端登录是入站收+回，不应被推导成 once。
func TestZBindRouteOnServerIsHandle(t *testing.T) {
	svc := bindService(RoleServer, KindNone)
	if err := checkBindRules("t.toml", &svc); err != nil {
		t.Fatal(err)
	}
	if k := svc.Routes[0].EffectiveKind(RoleServer); k != KindHandle {
		t.Fatalf("服务端登录应为 handle，实际 %q", k)
	}
}
