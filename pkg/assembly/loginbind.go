package assembly

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"unicode"

	"github.com/lucas-sw/prism/pkg/session"
	"google.golang.org/protobuf/proto"
)

// 本文件实现「登录身份防呆」：契约声明 bind 时，身份字段缺失或非法
// 不能再静默跳过绑定，而要让登录显式失败。
//
// 背景：绑定失败一旦被忽略，服务端既寻址不到这台设备（Session.Send
// 永远返回 ErrOffline），也没有任何日志与回包，是最难排查的一类故障。
// 因此这里的原则是 fail loudly：
//
//  1. 身份缺失（空串 / 全空白）→ 登录失败；
//  2. 身份含不可见字符、首尾空白、长度超限 → 登录失败（提示具体原因）；
//  3. 身份已被另一条活跃连接占用 → 登录失败（拒绝静默顶号）；
//  4. 业务自定义校验不通过 → 登录失败，错误原样透传。
//
// 生成的 bind.go 只负责「怎么从一个具体消息里取值」，判断规则全部在这里，
// 保证所有服务的行为一致、可单测。

// ErrInvalidDeviceID 表示登录身份缺失或格式非法。
var ErrInvalidDeviceID = errors.New("prism/assembly: invalid device id")

// MaxDeviceIDLen 是身份键的长度上限（字节）。
//
// 身份会进日志、缓存键与文件路径，过长说明客户端传错了东西
// （例如把整段 JSON 塞进了 device_mac），这里直接拒绝而不是等到下游出问题。
const MaxDeviceIDLen = 128

// LoginBinder 校验登录身份并返回实际绑定的键。
//
// 空身份或非法身份返回非 nil error；返回的 key 非空时才会绑定。
type LoginBinder func(key string) (string, error)

// LoginBindOption 定制 BindDeviceID 的行为。
type LoginBindOption func(*bindOptions)

type bindOptions struct {
	fieldName string
	check     func(key string) error
}

// WithBindField 指定身份字段名，仅用于错误信息。
func WithBindField(field string) LoginBindOption {
	return func(o *bindOptions) { o.fieldName = field }
}

// WithBindCheck 追加业务自定义校验（如 MAC 正则、白名单）。
//
// 校验在标准规则之后执行，入参是已规范化（去首尾空白）的身份。
func WithBindCheck(fn func(key string) error) LoginBindOption {
	return func(o *bindOptions) { o.check = fn }
}

// BindDeviceID 返回标准的身份校验器：规范化 + 合法性检查 + 自定义校验。
//
// 生成的 bind.go 用 RegisterLoginBind(assembly.BindDeviceID(
//
//	assembly.WithBindField("device_mac"),
//	assembly.WithBindCheck(...), // 可选
//	))
func BindDeviceID(opts ...LoginBindOption) LoginBinder {
	o := bindOptions{fieldName: "bind"}
	for _, fn := range opts {
		fn(&o)
	}
	return func(raw string) (string, error) {
		key, err := normalizeDeviceID(raw, o.fieldName)
		if err != nil {
			return "", err
		}
		if o.check != nil {
			if err := o.check(key); err != nil {
				// 必须包裹 ErrInvalidDeviceID：装配层据此判定「这是身份类拒绝，
				// 要回失败应答再断开」。只包业务错误会让拒绝原因发不出去，
				// 客户端只能看到连接消失（peer offline）。
				return "", fmt.Errorf("%w: %s = %q 未通过业务校验: %v",
					ErrInvalidDeviceID, o.fieldName, key, err)
			}
		}
		return key, nil
	}
}

// normalizeDeviceID 去首尾空白并校验字符集合。
//
// 允许任意可打印字符（含中文、冒号、短横线）：设备身份可能是 MAC、
// 终端号或序列号，框架不假设具体格式，只拒绝「一定有问题」的输入。
func normalizeDeviceID(raw, field string) (string, error) {
	// 去首尾空白属于纠错而非拒绝：绑定与查询都必须用规范化后的键，
	// 否则 " dev-1" 与 "dev-1" 会被当成两台设备。
	key := strings.TrimSpace(raw)
	if key == "" {
		return "", fmt.Errorf("%w: 登录报文的 %s 为空 -> Hint: 客户端填一个稳定的设备标识（如 MAC 或终端号）",
			ErrInvalidDeviceID, field)
	}
	if len(key) > MaxDeviceIDLen {
		return "", fmt.Errorf("%w: %s 长度为 %d 字节，超过上限 %d -> Hint: 身份只应放设备标识，不要塞入整段报文",
			ErrInvalidDeviceID, field, len(key), MaxDeviceIDLen)
	}
	for i, r := range key {
		if unicode.IsPrint(r) && r != unicode.ReplacementChar {
			continue
		}
		return "", fmt.Errorf("%w: %s 第 %d 个字符 U+%04X 不可打印 -> Hint: 身份只允许可打印字符",
			ErrInvalidDeviceID, field, i+1, r)
	}
	return key, nil
}

// RegisterLoginBind 装上身份校验器（生成的 bind.go 在 init 里调用）。
//
// 传 nil 表示恢复默认行为：空身份跳过绑定。
func RegisterLoginBind(b LoginBinder) {
	bootMu.Lock()
	defer bootMu.Unlock()
	loginBind = b
}

var (
	// bootMu 保护 loginBind：生成的 bind.go 在 init 里写入，
	// 同一进程内的测试可能并发读写。
	bootMu sync.RWMutex
	// loginBind 是当前生效的身份校验器；nil 表示不校验。
	loginBind LoginBinder
)

// currentLoginBind 读取当前生效的身份校验器。
func currentLoginBind() LoginBinder {
	bootMu.RLock()
	defer bootMu.RUnlock()
	return loginBind
}

// bindPeer 校验并绑定身份；失败时返回可直接回包的错误。
//
// 调用方（入站 handler）负责把 error 变成失败应答并断开连接。
func (r *Runtime) bindPeer(p *session.Peer, raw string) error {
	bind := currentLoginBind()
	key := raw
	if bind != nil {
		var err error
		key, err = bind(raw)
		if err != nil {
			return err
		}
	}
	if key == "" {
		// 未装校验器（旧工程）或校验器放行空值：保持旧语义，不绑定。
		return nil
	}
	if err := r.reg.Bind(p, key); err != nil {
		if errors.Is(err, session.ErrKeyInUse) {
			return fmt.Errorf("%w: 身份 %q 已被另一条活跃连接占用 -> Hint: 同一设备只能有一条连接；确认没有重复上电或进程未退干净",
				ErrInvalidDeviceID, key)
		}
		return fmt.Errorf("%w: 绑定身份 %q 失败: %v", ErrInvalidDeviceID, key, err)
	}
	r.onLogin(p, key)
	return nil
}

// ==================== 登录失败应答 ====================

// LoginReject 是登录被拒时回给客户端的结构化应答。
//
// 生成的 bind.go 通过 RegisterLoginReject 声明「怎么构造失败应答」，
// 装配层据此把拒绝原因真正写回对端——否则客户端只能看到连接消失
// （peer offline），排查成本与「静默不绑定」相当。
type LoginReject struct {
	// Cmd 是失败应答的命令号（通常是 LoginAns 的命令号）。
	Cmd uint32
	// New 构造应答原型；失败时用原型的反射信息填值。
	New func() proto.Message
	// Apply 把拒绝原因写进应答（如 Ok=false、Reason=err）。
	// 返回 false 表示放弃回包（保持默认行为）。
	Apply func(msg proto.Message, err error) bool
}

var (
	rejectMu sync.RWMutex
	// loginReject 是当前生效的失败应答构造器；nil 表示不回包。
	loginReject *LoginReject
)

// RegisterLoginReject 声明登录失败时回给客户端的应答；传 nil 关闭。
func RegisterLoginReject(r *LoginReject) {
	rejectMu.Lock()
	defer rejectMu.Unlock()
	loginReject = r
}

// currentLoginReject 读取失败应答构造器。
func currentLoginReject() *LoginReject {
	rejectMu.RLock()
	defer rejectMu.RUnlock()
	return loginReject
}

// rejectLogin 把登录拒绝转成协议应答；无可回包信息时返回 (0, nil)。
//
// 只处理登录身份类错误：其他错误保持原有语义（不回包），
// 避免把业务异常也塞进 LoginAns。
func rejectLogin(reqCmd uint32, err error) (uint32, any) {
	if !errors.Is(err, ErrInvalidDeviceID) {
		return 0, nil
	}
	r := currentLoginReject()
	if r == nil || r.New == nil || r.Apply == nil {
		return 0, nil
	}
	cmd := r.Cmd
	if cmd == 0 {
		cmd = reqCmd
	}
	msg := r.New()
	if !r.Apply(msg, err) {
		return 0, nil
	}
	return cmd, msg
}

// LoginErrorResponder 是 Blueprint.ErrorResponder 的默认实现：
// 登录身份被拒时回失败应答，其余错误保持不回包。
func LoginErrorResponder(_ context.Context, reqCmd uint32, _ any, err error) (uint32, any) {
	if err == nil {
		return 0, nil
	}
	return rejectLogin(reqCmd, err)
}

// ErrRequireLogin 表示连接尚未登录就发了业务帧。
var ErrRequireLogin = errors.New("prism/assembly: login required before other commands")
