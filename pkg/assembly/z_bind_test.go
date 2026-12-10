package assembly

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	pnet "github.com/lucas-sw/prism/pkg/net"
	"github.com/lucas-sw/prism/pkg/session"
	"github.com/lucas-sw/prism/pkg/wire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

// 本文件锁定「登录身份防呆」：bind 取不到合法身份时必须让登录失败。
//
// 回归背景：绑定曾用 `if key != ""` 静默跳过。后果是客户端拿到 LoginAns
// 以为登录成功，服务端却从未登记这台设备——Session.SendNoReply(id, ...)
// 永远返回 ErrOffline，两边都没有任何报错，是最难排查的一类故障。
//
// 命名：z_ 前缀与生成物的约定一致——这些用例锁定的是框架内置行为，
// 用户不需要也不应该改动。

// loginServer 启动一个声明了 LoginCmd 的服务端，并在 init 里装上校验器。
//
// 返回运行时、传输层与新连接的辅助函数。
func loginServer(t *testing.T, binder LoginBinder) (*Runtime, pnet.Transport, *stubProtocol) {
	t.Helper()
	t.Cleanup(func() { RegisterLoginBind(nil) })
	RegisterLoginBind(binder)

	cfg := minimalConfig("mem://z-bind")
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	t.Cleanup(func() { _ = rt.Shutdown(context.Background()) })
	return rt, tr, protoTbl
}

// dialLogin 建立一个客户端连接，返回连接与 ctx。
func dialLogin(t *testing.T, tr pnet.Transport, protoTbl *stubProtocol, id string) (*session.Peer, context.Context) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	conn, err := session.Dial(tr, "mem://z-bind", wire.Cmd16, protoTbl, id,
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn, ctx
}

// TestZLoginBindRejectsEmptyID 是核心回归：空身份必须登录失败，不能静默放过。
func TestZLoginBindRejectsEmptyID(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	_, err := conn.Call(ctx, 0x00, []byte(""))
	if err == nil {
		t.Fatal("空身份必须登录失败，实际成功")
	}

	// 设备表里绝不能出现空键或任何登记。
	if n := len(rt.reg.Devices()); n != 0 {
		t.Fatalf("拒绝登录后不应登记任何设备，实际 %v", rt.reg.Devices())
	}
}

// TestZLoginBindRejectsInvalidFormat 锁定 bind_method 规则生效。
func TestZLoginBindRejectsInvalidFormat(t *testing.T) {
	cases := []struct {
		name string
		id   string
		ok   bool
	}{
		{"冒号分隔 MAC", "AA:BB:CC:DD:EE:FF", true},
		{"短横线 MAC", "aa-bb-cc-dd-ee-ff", true},
		{"无分隔 12 位", "aabbccddeeff", true},
		{"位数不足", "AA:BB:CC", false},
		{"含非十六进制", "GG:BB:CC:DD:EE:FF", false},
		{"纯文本", "not-a-mac", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rt, tr, protoTbl := loginServer(t, BindDeviceID(
				WithBindField("device_mac"),
				WithBindCheck(func(id string) error {
					// 与生成的 bind_method = "mac" 规则等价：12 位十六进制，
					// 可带 ":" / "-" 分隔，避免用前缀硬编码放行半截 MAC。
					hex := strings.NewReplacer(":", "", "-", "").Replace(id)
					if len(hex) != 12 {
						return errors.New("MAC 地址格式不正确")
					}
					for _, r := range hex {
						if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
							return errors.New("MAC 地址含非十六进制字符")
						}
					}
					return nil
				}),
			))
			conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

			_, err := conn.Call(ctx, 0x00, []byte(c.id))
			if c.ok && err != nil {
				t.Fatalf("%q 应登录成功，实际: %v", c.id, err)
			}
			if !c.ok && err == nil {
				t.Fatalf("%q 应登录失败，实际成功", c.id)
			}
			if c.ok {
				if _, found := rt.To(c.id); !found {
					t.Fatalf("登录成功后应能按身份寻址 %q，设备表=%v", c.id, rt.reg.Devices())
				}
			}
		})
	}
}

// TestZLoginBindNormalizesWhitespace：首尾空白按纠错处理，绑定规范化后的键。
func TestZLoginBindNormalizesWhitespace(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	if _, err := conn.Call(ctx, 0x00, []byte("  dev-7 \t")); err != nil {
		t.Fatalf("带首尾空白的身份应登录成功: %v", err)
	}
	if _, found := rt.To("dev-7"); !found {
		t.Fatalf("应绑定规范化后的键 dev-7，实际设备表=%v", rt.reg.Devices())
	}
	if _, found := rt.To("  dev-7 \t"); found {
		t.Fatal("不应绑定未规范化的原始键")
	}
}

// TestZLoginBindRejectsDuplicateID：同一身份的第二条活跃连接必须被拒绝，不能静默顶号。
func TestZLoginBindRejectsDuplicateID(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))

	first, ctx1 := dialLogin(t, tr, protoTbl, "dev-a")
	if _, err := first.Call(ctx1, 0x00, []byte("same-id")); err != nil {
		t.Fatalf("第一条连接应登录成功: %v", err)
	}

	second, ctx2 := dialLogin(t, tr, protoTbl, "dev-b")
	_, err := second.Call(ctx2, 0x00, []byte("same-id"))
	if err == nil {
		t.Fatal("重复身份的第二条连接必须登录失败")
	}
	if !errors.Is(err, session.ErrOffline) {
		t.Fatalf("重复身份的连接应被断开，实际: %v", err)
	}
	if _, found := rt.To("same-id"); !found {
		t.Fatal("原连接的身份绑定不应被顶掉")
	}
}

// TestZLoginRejectReply：装了失败应答器后，客户端拿到的不是「连接消失」，
// 而是服务端带回来的拒绝原因。
func TestZLoginRejectReply(t *testing.T) {
	t.Cleanup(func() { RegisterLoginReject(nil) })
	RegisterLoginReject(&LoginReject{
		Cmd: 0x80,
		New: func() proto.Message { return wrapperspb.String("") },
		Apply: func(m proto.Message, err error) bool {
			m.(*wrapperspb.StringValue).Value = err.Error()
			return true
		},
	})
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	reply, err := conn.Call(ctx, 0x00, []byte(""))
	if err != nil {
		t.Fatalf("应收到失败应答而不是连接错误: %v", err)
	}
	if len(reply) == 0 {
		t.Fatal("失败应答不应为空")
	}
	// stub 协议的 Encode 就是「字符串原样作为载荷」，直接读字节即可。
	text := string(reply)
	for _, want := range []string{"invalid device id", "为空"} {
		if !strings.Contains(text, want) {
			t.Fatalf("拒绝原因应包含 %q，实际: %q", want, text)
		}
	}
	if len(rt.reg.Devices()) != 0 {
		t.Fatalf("被拒的设备不应登记，实际 %v", rt.reg.Devices())
	}
}

// TestZLoginRejectOnlyForIdentity：失败应答只覆盖身份类错误，
// 业务自己返回的错误保持原语义（不回包），避免误伤。
func TestZLoginRejectOnlyForIdentity(t *testing.T) {
	if cmd, _ := rejectLogin(0x00, errors.New("业务错误")); cmd != 0 {
		t.Fatalf("非身份错误不应回包，得到 cmd=0x%02X", cmd)
	}
	// 未装应答器：即便错误是身份类，也应安静地不回包（保持旧行为）。
	t.Cleanup(func() { RegisterLoginReject(nil) })
	RegisterLoginReject(nil)
	if cmd, resp := rejectLogin(0x00, fmt.Errorf("包裹: %w", ErrInvalidDeviceID)); cmd != 0 || resp != nil {
		t.Fatalf("未装应答器时不应回包，得到 (0x%02X, %v)", cmd, resp)
	}
}

// TestZLoginBindRejectsControlChars：不可打印字符必须被拒绝（否则日志与路径都会被污染）。
func TestZLoginBindRejectsControlChars(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	if _, err := conn.Call(ctx, 0x00, []byte("dev\x00-1")); err == nil {
		t.Fatal("含空字节的身份必须登录失败")
	}
	if len(rt.reg.Devices()) != 0 {
		t.Fatalf("拒绝后不应登记设备，实际 %v", rt.reg.Devices())
	}
}

// TestZLoginBindRejectsTooLong：超长身份说明客户端传错了字段，必须拒绝。
func TestZLoginBindRejectsTooLong(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, BindDeviceID(WithBindField("device_mac")))
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	long := strings.Repeat("a", MaxDeviceIDLen+1)
	if _, err := conn.Call(ctx, 0x00, []byte(long)); err == nil {
		t.Fatal("超长身份必须登录失败")
	}
	if len(rt.reg.Devices()) != 0 {
		t.Fatalf("拒绝后不应登记设备，实际 %v", rt.reg.Devices())
	}
}

// TestZLoginBindLegacyNoBinder：未装校验器时保持旧语义（空身份不绑定、不报错），
// 保证已在用的工程升级框架后行为不变。
func TestZLoginBindLegacyNoBinder(t *testing.T) {
	rt, tr, protoTbl := loginServer(t, nil)
	conn, ctx := dialLogin(t, tr, protoTbl, "dev-1")

	if _, err := conn.Call(ctx, 0x00, []byte("")); err != nil {
		t.Fatalf("未装校验器时空身份不应报错: %v", err)
	}
	if len(rt.reg.Devices()) != 0 {
		t.Fatalf("空身份不应登记设备，实际 %v", rt.reg.Devices())
	}

	// 非空身份在旧语义下仍应正常绑定，保证兼容路径可用。
	conn2, ctx2 := dialLogin(t, tr, protoTbl, "dev-2")
	if _, err := conn2.Call(ctx2, 0x00, []byte("dev-2")); err != nil {
		t.Fatalf("非空身份应绑定: %v", err)
	}
	if _, found := rt.To("dev-2"); !found {
		t.Fatalf("应能寻址 dev-2，设备表=%v", rt.reg.Devices())
	}
}

// TestZBindDeviceIDRules 单测校验器本身：不依赖网络，覆盖各条拒绝路径。
func TestZBindDeviceIDRules(t *testing.T) {
	// 无自定义规则：只做内置校验。
	base := BindDeviceID(WithBindField("terminal_id"))
	okCases := []string{"dev-1", "AA:BB:CC:DD:EE:FF", "终端-001", "7"}
	for _, in := range okCases {
		if got, err := base(in); err != nil || got != in {
			t.Fatalf("%q 应通过，得到 (%q, %v)", in, got, err)
		}
	}
	badCases := []struct {
		in   string
		want string // 错误里应包含的片段
	}{
		{"", "为空"},
		{"   ", "为空"},
		{strings.Repeat("x", MaxDeviceIDLen+1), "超过上限"},
		{"a\x01b", "不可打印"},
		{"a\x7fb", "不可打印"},
	}
	for _, c := range badCases {
		_, err := base(c.in)
		if err == nil {
			t.Fatalf("%q 应被拒绝", c.in)
		}
		if !errors.Is(err, ErrInvalidDeviceID) {
			t.Fatalf("%q 的错误应包裹 ErrInvalidDeviceID: %v", c.in, err)
		}
		if !strings.Contains(err.Error(), c.want) {
			t.Fatalf("%q 的错误应包含 %q，实际: %v", c.in, c.want, err)
		}
	}

	// 自定义校验在规范化之后执行，拿到的是去空白后的值。
	custom := BindDeviceID(WithBindField("f"), WithBindCheck(func(id string) error {
		if id != "clean" {
			t.Fatalf("自定义校验应拿到规范化后的值，实际 %q", id)
		}
		return nil
	}))
	if _, err := custom("  clean  "); err != nil {
		t.Fatalf("自定义校验: %v", err)
	}
}

// TestZBindDeviceIDConcurrent 保证校验器注册与读取并发安全（gen 的 init 与运行时并行）。
func TestZBindDeviceIDConcurrent(t *testing.T) {
	t.Cleanup(func() { RegisterLoginBind(nil) })
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			RegisterLoginBind(BindDeviceID(WithBindField("f")))
		}
	}()
	for i := 0; i < 200; i++ {
		_ = currentLoginBind()
	}
	<-done
}

// TestZRequireLoginRejectsPreLoginFrame 锁定「连接建立后第一件事是登录」。
//
// 未登录就发业务帧：服务端必须拒绝，而不是在 ClientID 为空的半就绪连接上
// 执行业务——那种情况下回包与定向推送都会失败，且没人知道为什么。
func TestZRequireLoginRejectsPreLoginFrame(t *testing.T) {
	t.Cleanup(func() { RegisterLoginBind(nil) })
	RegisterLoginBind(BindDeviceID(WithBindField("device_mac")))

	cfg := minimalConfig("mem://z-require")
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00, 0x01)

	rt, err := Build(cfg, Blueprint{
		Protocol:     protoTbl,
		Transport:    tr,
		LoginCmd:     0x00,
		LoginKey:     func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		RequireLogin: true,
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
			0x01: func(c *interaction.Context) error { c.Resp = wrapperspb.String("biz"); return nil },
		},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	conn, err := session.Dial(tr, "mem://z-require", wire.Cmd16, protoTbl, "dev-1",
		func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer func() { _ = conn.Close() }()

	// 登录前发业务帧：不应拿到正常应答。
	if _, err := conn.Call(ctx, 0x01, []byte("too-early")); err == nil {
		t.Fatal("登录前发业务帧应被拒绝")
	}
	if len(rt.Devices()) != 0 {
		t.Fatalf("被拒的连接不应登记设备，实际 %v", rt.Devices())
	}
}

// TestZDevicesAndOnline 锁定服务端的设备清单与在线判断（定向发送的前提）。
func TestZDevicesAndOnline(t *testing.T) {
	t.Cleanup(func() { RegisterLoginBind(nil) })
	RegisterLoginBind(BindDeviceID(WithBindField("device_mac")))

	cfg := minimalConfig("mem://z-devices")
	tr := pnet.NewInProcessTransport()
	protoTbl := newStub(0x80, 0x00)

	rt, err := Build(cfg, Blueprint{
		Protocol:  protoTbl,
		Transport: tr,
		LoginCmd:  0x00,
		LoginKey:  func(m proto.Message) string { return m.(*wrapperspb.StringValue).Value },
		Handlers: map[uint32]interaction.Handler{
			0x00: func(c *interaction.Context) error { c.Resp = wrapperspb.String("ok"); return nil },
		},
	})
	if err != nil {
		t.Fatalf("build: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := rt.Start(ctx); err != nil {
		t.Fatalf("start: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	var conns []*session.Peer
	for _, id := range []string{"dev-b", "dev-a"} {
		conn, err := session.Dial(tr, "mem://z-devices", wire.Cmd16, protoTbl, id,
			func(*session.Peer) map[uint32]session.HandlerFunc { return nil })
		if err != nil {
			t.Fatalf("dial %s: %v", id, err)
		}
		conns = append(conns, conn)
		if _, err := conn.Call(ctx, 0x00, []byte(id)); err != nil {
			t.Fatalf("%s 登录失败: %v", id, err)
		}
	}
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()

	ids := rt.Devices()
	if len(ids) != 2 || ids[0] != "dev-a" || ids[1] != "dev-b" {
		t.Fatalf("设备清单应为有序的 [dev-a dev-b]，实际 %v", ids)
	}
	if !rt.IsOnline("dev-a") || !rt.IsOnline("dev-b") {
		t.Fatalf("两台设备都应在线，实际 %v", ids)
	}
	if rt.IsOnline("dev-missing") || rt.IsOnline("") {
		t.Fatal("不存在或空身份不应报告在线")
	}
}

// TestZBindCheckFailureIsIdentityError 锁定「自定义规则失败也要回拒绝应答」。
//
// 回归背景：bind_method 生成的校验错误只包裹了业务错误，
// 没有包裹 ErrInvalidDeviceID，装配层因此不认为这是身份类拒绝，
// 拒绝原因发不出去——客户端只看到连接消失。
func TestZBindCheckFailureIsIdentityError(t *testing.T) {
	b := BindDeviceID(
		WithBindField("device_mac"),
		WithBindCheck(func(string) error { return errors.New("格式不对") }),
	)
	_, err := b("whatever")
	if err == nil {
		t.Fatal("应校验失败")
	}
	if !errors.Is(err, ErrInvalidDeviceID) {
		t.Fatalf("自定义校验失败必须包裹 ErrInvalidDeviceID，实际: %v", err)
	}
	// 也该被拒绝应答识别：装上应答器后必须能构造成 LoginAns。
	t.Cleanup(func() { RegisterLoginReject(nil) })
	RegisterLoginReject(&LoginReject{
		Cmd: 0x81,
		New: func() proto.Message { return wrapperspb.String("") },
		Apply: func(m proto.Message, err error) bool {
			m.(*wrapperspb.StringValue).Value = err.Error()
			return true
		},
	})
	cmd, resp := rejectLogin(0x01, err)
	if cmd != 0x81 || resp == nil {
		t.Fatalf("身份类错误应能构造失败应答，得到 (0x%02X, %v)", cmd, resp)
	}
}
