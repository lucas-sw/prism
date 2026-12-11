package ir

import (
	"fmt"
	"strings"
	"time"
)

func checkRoutes(path string, svc Service) error {
	seenReq := map[string]bool{}
	seenName := map[string]bool{}
	seenCmd := map[string]bool{}
	seenResp := map[string]bool{}

	for _, r := range svc.Routes {
		if seenReq[r.Req] {
			return fmt.Errorf("[ir:route] %s: 请求消息 %q 重复声明", rel(path), r.Req)
		}
		seenReq[r.Req] = true

		if seenName[r.Name] {
			return fmt.Errorf("[ir:route] %s: 路由方法名 %q 重复 -> Hint: 用 name = \"...\" 区分", rel(path), r.Name)
		}
		seenName[r.Name] = true

		if r.HasCmd {
			k := string(r.From) + ":" + fmt.Sprint(r.Cmd)
			if seenCmd[k] {
				return fmt.Errorf("[ir:route] %s: (from=%s, req_cmd=0x%02X) 重复", rel(path), r.From, r.Cmd)
			}
			seenCmd[k] = true
		}
		if r.HasResp {
			k := fmt.Sprint(r.RespCmd)
			if seenResp[k] {
				return fmt.Errorf("[ir:route] %s: resp_cmd 0x%02X 重复", rel(path), r.RespCmd)
			}
			seenResp[k] = true
		}
	}

	// 本地任务不能和路由方法重名：两者都会生成同名方法。
	for _, t := range svc.Tasks {
		if seenName[t.Name] {
			return fmt.Errorf("[ir:task] %s: 任务名 %q 与已有路由方法重名", rel(path), t.Name)
		}
		seenName[t.Name] = true
	}
	return nil
}

// checkModelOptions 按处理器形态校验可选属性。
//
//	kind       方向      resp   interval  interval_from  bind
//	handle     入站       ✓       ✗          ✗            ✓
//	notify     入站       ✗       ✗          ✗            ✓
//	once       出站      任意     ✗          ✗            ✓
//	periodic   出站      任意     ✓          ✓(需 resp)    ✓
func checkModelOptions(path string, i int, r Route, role Role) error {
	where := fmt.Sprintf("[ir:route] %s: 第 %d 条(%s)", rel(path), i+1, r.Name)
	incoming := r.Incoming(role)

	switch r.Kind {
	case KindHandle:
		if !incoming {
			return fmt.Errorf("%s: kind = handle 只能写在本端接收的路由上 -> Hint: handle 表示「收到报文并回包」", where)
		}
		if r.Resp == "" {
			return fmt.Errorf("%s: kind = handle 需要 resp -> Hint: 只收不回请用 kind = notify", where)
		}
	case KindNotify:
		if !incoming {
			return fmt.Errorf("%s: kind = notify 只能写在本端接收的路由上", where)
		}
		if r.Resp != "" {
			return fmt.Errorf("%s: kind = notify 不能声明 resp -> Hint: 要回包请用 kind = handle", where)
		}
	case KindOnce, KindPeriodic, KindEmit:
		if incoming {
			return fmt.Errorf("%s: kind = %s 只能写在本端发起的路由上 -> Hint: 接收端由对端报文驱动", where, r.Kind)
		}
		if r.Kind == KindPeriodic && r.Interval <= 0 {
			return fmt.Errorf("%s: kind = periodic 需要 interval -> Hint: interval = \"4s\"", where)
		}
		if r.Kind == KindEmit && r.Interval > 0 {
			return fmt.Errorf("%s: kind = emit 不能声明 interval -> Hint: 周期发送请用 kind = periodic", where)
		}
		if r.Kind == KindOnce && r.Interval > 0 {
			return fmt.Errorf("%s: kind = once 不能声明 interval -> Hint: 周期发送请用 kind = periodic", where)
		}
	default:
		return fmt.Errorf("%s: 未知 kind %q -> Hint: handle / notify / once / periodic / emit", where, r.Kind)
	}

	if err := checkIntervalTaskPair(r); err != nil {
		return fmt.Errorf("%s: %w", where, err)
	}
	if r.IntervalFrom != "" {
		if role != RoleClient {
			return fmt.Errorf("%s: interval_from 只能用在客户端 -> Hint: 服务端的周期任务不归属于单台设备", where)
		}
		if r.Resp == "" {
			return fmt.Errorf("%s: interval_from 需要应答报文（resp）才能读取新周期", where)
		}
	}
	// public 表示「其他模块可经 app.<Svc> 调用」：
	//   - 入站路由：暴露处理能力；
	//   - emit 路由：暴露发送能力（由业务手动推送，天然没有接收冲突）。
	if r.Public && !incoming && r.Kind != KindEmit {
		return fmt.Errorf("%s: public 只能标在本端接收或 kind = emit 的路由上 -> Hint: 本端发起的周期/一次性任务不对外暴露", where)
	}
	if r.Resp == "" && r.HasResp {
		return fmt.Errorf("%s: 声明了 resp_cmd 却没有 resp -> Hint: 单向通知不放回包", where)
	}
	return nil
}

// resolveKinds 为未写 kind 的路由补默认值，并统一校验。
//
// 兼容旧契约：没有 kind 时按方向与 resp 推导；
// 旧写法 [route.trigger] 里的 interval / login_after 也映射成 kind。
func resolveKinds(path string, svc *Service) error {
	for i := range svc.Routes {
		r := &svc.Routes[i]
		if r.Trigger.Enabled() && r.Incoming(svc.Role) {
			return fmt.Errorf("[ir:route] %s: 第 %d 条(%s) 由对端发起，trigger 永远不会触发 -> Hint: 发送时机只能写在本端发起的路由上",
				rel(path), i+1, r.Name)
		}
		if r.Kind == KindNone {
			switch {
			case r.Outgoing(svc.Role) && r.Interval > 0:
				r.Kind = KindPeriodic
			case r.Outgoing(svc.Role) && r.Trigger.Interval > 0:
				r.Kind, r.Interval = KindPeriodic, r.Trigger.Interval
			case r.Outgoing(svc.Role) && r.Trigger.LoginAfter > 0:
				r.Kind = KindOnce
			case r.Incoming(svc.Role) && r.Resp != "":
				r.Kind = KindHandle
			case r.Incoming(svc.Role):
				r.Kind = KindNotify
			}
		}
		if r.Kind == KindNone {
			continue // 本端发起但没声明 kind：保持旧行为，不生成方法
		}
		if err := checkModelOptions(path, i, *r, svc.Role); err != nil {
			return err
		}
	}
	return nil
}

// normalizeTask 归一化一条本地周期任务。
func normalizeTask(path string, i int, raw taskRaw) (LocalTask, error) {
	name := strings.TrimSpace(raw.Name)
	if name == "" {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条缺少 name", rel(path), i+1)
	}
	if !isIdent(name) {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条 name = %q 不是合法 Go 标识符 -> Hint: 用 CleanCache 这类驼峰名", rel(path), i+1, name)
	}
	d, err := time.ParseDuration(strings.TrimSpace(raw.Interval))
	if err != nil || d <= 0 {
		return LocalTask{}, fmt.Errorf("[ir:task] %s: 第 %d 条 interval 非法 -> Hint: 如 \"10m\"", rel(path), i+1)
	}
	return LocalTask{Name: name, Interval: d}, nil
}

// normalizeBind 把契约里的 bind 统一成 proto 的 snake_case 写法。
//
// proto 里字段写 terminalId，契约里写 terminal_id 或 terminalId 都应生效；
// 统一成一种形式后，字段查找与错误提示才不会「看起来有却找不到」。

func checkConflicts(proj *Project) error {
	seen := map[string]string{}
	names := map[string]bool{}
	for _, svc := range proj.Services {
		if names[svc.Name] {
			return fmt.Errorf("[ir:conflict] 服务名 %q 重复", svc.Name)
		}
		names[svc.Name] = true

		if svc.Role != RoleServer {
			continue
		}
		key := svc.Scheme + "://" + svc.Addr
		if prev, dup := seen[key]; dup {
			return fmt.Errorf("[ir:conflict] %s 与 %s 都监听 %s -> Hint: 一个进程内同协议同地址只能有一个 server", prev, svc.Name, key)
		}
		seen[key] = svc.Name
	}
	return nil
}

// readModule 读取 go.mod 的 module 行。
