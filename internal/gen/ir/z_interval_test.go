package ir

import (
	"strings"
	"testing"
)

// 本文件锁定「周期从哪来」的三条规则：
//
//  1. 登录成功后周期任务才开始计时（由资源装配层保证，这里只锁契约表达）；
//  2. periodic 路由的应答可以改**自己**的周期（心跳自报周期）；
//  3. 登录（once）应答可以改**别的**周期任务（服务端在登录应答里下发心跳周期）。
//
// 第 3 条是真实协议里最常见的一种：设备刚连上时不知道心跳多快，
// 由服务端在登录应答里告诉它。没有它就只能把周期写死在客户端契约里。

// intervalService 构造「登录 + 心跳」的客户端服务。
func intervalService(intervalTask string) Service {
	return Service{
		Name: "cli", Role: RoleClient,
		Routes: []Route{
			{
				Name: "Login", From: RoleClient, Req: "LoginReq", Resp: "LoginAns",
				Cmd: 0x01, HasCmd: true, RespCmd: 0x81, HasResp: true,
				Bind: "device_mac", Kind: KindOnce,
				IntervalFrom: "heartbeat_sec", IntervalTask: intervalTask,
			},
			{
				Name: "Heartbeat", From: RoleClient, Req: "HbReq", Resp: "HbAns",
				Cmd: 0x02, HasCmd: true, RespCmd: 0x82, HasResp: true,
				Kind: KindPeriodic,
			},
		},
	}
}

// TestZIntervalFromLoginTargetsTask：登录应答按 interval_task 改目标任务的周期。
func TestZIntervalFromLoginTargetsTask(t *testing.T) {
	svc := intervalService("Heartbeat")
	if err := resolveIntervalTasks("t.toml", &svc); err != nil {
		t.Fatalf("合法目标不应报错: %v", err)
	}
	if got := svc.Routes[0].IntervalTask; got != "Heartbeat" {
		t.Fatalf("interval_task 应保留为 Heartbeat，实际 %q", got)
	}
}

// TestZIntervalFromLoginUnknownTask：指向不存在的任务必须报错并列出可选值。
func TestZIntervalFromLoginUnknownTask(t *testing.T) {
	svc := intervalService("Nope")
	err := resolveIntervalTasks("t.toml", &svc)
	if err == nil {
		t.Fatal("未知 interval_task 应报错")
	}
	if !strings.Contains(err.Error(), "Heartbeat") {
		t.Fatalf("错误应列出可选任务名，实际: %v", err)
	}
}

// TestZIntervalFromLoginAutoSingle：只有一个周期任务时允许省略 interval_task。
func TestZIntervalFromLoginAutoSingle(t *testing.T) {
	svc := intervalService("")
	if err := resolveIntervalTasks("t.toml", &svc); err != nil {
		t.Fatalf("唯一周期任务应可自动推导: %v", err)
	}
	if got := svc.Routes[0].IntervalTask; got != "Heartbeat" {
		t.Fatalf("应自动推导为 Heartbeat，实际 %q", got)
	}
}

// TestZIntervalFromLoginAmbiguous：多个周期任务时必须显式指定，不能猜。
func TestZIntervalFromLoginAmbiguous(t *testing.T) {
	svc := intervalService("")
	svc.Routes = append(svc.Routes, Route{
		Name: "Stat", From: RoleClient, Req: "StatReq", Resp: "StatAns",
		Cmd: 0x03, HasCmd: true, RespCmd: 0x83, HasResp: true, Kind: KindPeriodic,
	})
	err := resolveIntervalTasks("t.toml", &svc)
	if err == nil {
		t.Fatal("多个周期任务且未指定 interval_task 时应报错")
	}
	if !strings.Contains(err.Error(), "interval_task") {
		t.Fatalf("错误应提示用 interval_task 指明目标，实际: %v", err)
	}
}

// TestZIntervalTaskRequiresIntervalFrom：单独写 interval_task 没有意义。
func TestZIntervalTaskRequiresIntervalFrom(t *testing.T) {
	svc := intervalService("")
	svc.Routes[0].IntervalFrom = ""
	svc.Routes[0].IntervalTask = "Heartbeat"
	if err := resolveIntervalTasks("t.toml", &svc); err != nil {
		t.Fatalf("resolveIntervalTasks 只处理有 interval_from 的路由: %v", err)
	}
	// 互斥校验在 normalizeRoute 里，这里直接验证判定函数的行为。
	if err := checkIntervalTaskPair(Route{Kind: KindOnce, IntervalTask: "Heartbeat"}); err == nil {
		t.Fatal("只有 interval_task 没有 interval_from 应报错")
	}
	if err := checkIntervalTaskPair(Route{Kind: KindPeriodic, IntervalFrom: "sec", IntervalTask: "Heartbeat"}); err == nil {
		t.Fatal("periodic 不应再指定 interval_task（它只能改自己）")
	}
	if err := checkIntervalTaskPair(Route{Kind: KindOnce, IntervalFrom: "sec", IntervalTask: "Heartbeat"}); err != nil {
		t.Fatalf("登录 + 两者齐全应合法: %v", err)
	}
}
