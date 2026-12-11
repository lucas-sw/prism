package ir

import (
	"fmt"
	"sort"
)

// 本文件把「bind = 登录帧」这条约定固化成结构校验。
//
// bind 的职责有两个，缺一不可：
//
//  1. 告诉框架「哪一帧是登录帧」——服务端据此在收到该帧后登记身份，
//     从而具备「按 clientID 定向发送」的能力。身份必须取一个业务上
//     唯一的字段，否则寻址没有意义，所以 bind 指向的是字段名。
//  2. 告诉会话层「连接建立后第一件事就是登录」——客户端侧这条路由
//     必须是 once（连上就发），且排在其它一次性任务之前。
//
// 早期实现把这两点留给用户自觉：客户端漏写 kind = "once" 时，
// 路由会被推成「入站 handle」，既不生成登录方法、Once() 也返回 nil，
// 于是登录永远不发、服务端永远绑不上设备，而 prism generate 一路成功、工程照样编译。
// 这里把这些情况全部变成生成期错误。

// checkBindRules 校验 bind 路由的完整性，并补齐可推导的部分。
//
// 规则：
//   - 至多一条 bind 路由（多条时无法判断哪一帧才是登录帧）；
//   - 登录帧必须有应答（客户端要知道成败，服务端才有机会回拒绝原因）；
//   - 客户端侧的 bind 路由必须是一次性发送：未写 kind 时自动推导为 once，
//     写成别的 kind 则报错。
func checkBindRules(path string, svc *Service) error {
	var binds []int
	for i, r := range svc.Routes {
		if r.Bind != "" {
			binds = append(binds, i)
		}
	}
	if len(binds) == 0 {
		return nil
	}
	if len(binds) > 1 {
		names := make([]string, 0, len(binds))
		for _, i := range binds {
			names = append(names, svc.Routes[i].Name)
		}
		return fmt.Errorf("[ir:bind] %s: 声明了 %d 条 bind 路由 %v -> Hint: 一个服务只能有一帧登录，多条时框架无法判断用哪条登记身份",
			rel(path), len(binds), names)
	}

	r := &svc.Routes[binds[0]]
	if r.Resp == "" {
		return fmt.Errorf("[ir:bind] %s: 登录路由 %s 没有 resp -> Hint: 登录必须回包，客户端才能知道成败（也才有机会收到拒绝原因）",
			rel(path), r.Name)
	}

	// 客户端侧：登录是本端发起的「连上就发」，必须是 once。
	// 未写 kind 时按 bind 的语义推导，而不是让它落成入站 handle。
	if svc.Role == RoleClient {
		switch r.Kind {
		case KindNone:
			r.Kind = KindOnce
		case KindOnce:
			// 显式声明，无需处理。
		default:
			return fmt.Errorf("[ir:bind] %s: 登录路由 %s 的 kind = %q 非法 -> Hint: 登录是本端连接建立后第一件事，只能写 kind = \"once\"（或省略由 bind 推导）",
				rel(path), r.Name, r.Kind)
		}
	}
	return nil
}

// resolveIntervalTasks 把 interval_task 落到具体任务名。
//
// 登录帧（once）自己的名字不是周期任务，SetTimer("Login", d) 会返回 ErrNoTask，
// 所以必须指向真正的周期任务：写了 interval_task 就用它，
// 没写且全服务只有一个周期任务时自动推导，否则报错要求显式指定。
func resolveIntervalTasks(path string, svc *Service) error {
	// 可被设置周期的任务：periodic 路由 + [[task]] 本地任务。
	known := map[string]bool{}
	for _, r := range svc.Routes {
		if r.Kind == KindPeriodic {
			known[r.Name] = true
		}
	}
	for _, t := range svc.Tasks {
		known[t.Name] = true
	}

	for i := range svc.Routes {
		r := &svc.Routes[i]
		if r.IntervalFrom == "" || r.Kind != KindOnce {
			continue
		}
		if r.IntervalTask != "" {
			if !known[r.IntervalTask] {
				return fmt.Errorf("[ir:interval] %s: 登录路由 %s 的 interval_task = %q 不是周期任务 -> Hint: 可选值 %v",
					rel(path), r.Name, r.IntervalTask, sortedTaskNames(svc))
			}
			continue
		}
		// 未显式指定：只有唯一周期任务时才敢猜。
		var candidates []string
		for _, rt := range svc.Routes {
			if rt.Kind == KindPeriodic {
				candidates = append(candidates, rt.Name)
			}
		}
		for _, t := range svc.Tasks {
			candidates = append(candidates, t.Name)
		}
		if len(candidates) != 1 {
			return fmt.Errorf("[ir:interval] %s: 登录路由 %s 用 interval_from 下发周期，但存在 %d 个周期任务 %v -> Hint: 用 interval_task 指明改哪一个",
				rel(path), r.Name, len(candidates), candidates)
		}
		r.IntervalTask = candidates[0]
	}
	return nil
}

// sortedTaskNames 返回可设置周期的任务名（用于错误提示）。
func sortedTaskNames(svc *Service) []string {
	var out []string
	for _, r := range svc.Routes {
		if r.Kind == KindPeriodic {
			out = append(out, r.Name)
		}
	}
	for _, t := range svc.Tasks {
		out = append(out, t.Name)
	}
	sort.Strings(out)
	return out
}

// checkIntervalTaskPair 校验 interval_from / interval_task 的配对关系。
//
//   - periodic：应答改自己，不需要 interval_task；
//   - once（登录）：应答下发别的任务，需要 interval_task（可推导）；
//   - 只写 interval_task 没有字段来源，无法工作。
func checkIntervalTaskPair(r Route) error {
	if r.IntervalFrom == "" {
		if r.IntervalTask != "" {
			return fmt.Errorf("interval_task 必须与 interval_from 一起用 -> Hint: interval_from 指向应答里的字段，interval_task 指向被改的任务")
		}
		return nil
	}
	if r.Kind != KindPeriodic && r.Kind != KindOnce {
		return fmt.Errorf("interval_from 只能用于 kind = periodic 或 kind = once -> Hint: periodic 改自身周期，once 用登录应答下发周期")
	}
	if r.Kind == KindPeriodic && r.IntervalTask != "" {
		return fmt.Errorf("kind = periodic 已经有了自己的周期 -> Hint: interval_task 只用于 once（登录下发周期）")
	}
	return nil
}
