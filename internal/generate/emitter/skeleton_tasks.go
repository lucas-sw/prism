package emitter

// 本文件生成本地周期任务与 timer 骨架。

import (
	"fmt"
	"strings"
	"time"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

func emitTaskDecl(p *ir.Project, svc ir.Service) ([]byte, error) {
	g := goFile("handler")
	inter := g.Use("github.com/lucas-sw/prism/pkg/interaction")

	once := svc.OnceRoutes()
	periodic := svc.PeriodicRoutes()
	locals := svc.Tasks

	var names []string
	for _, r := range once {
		names = append(names, r.Name)
	}
	for _, r := range periodic {
		names = append(names, r.Name)
	}
	for _, t := range locals {
		names = append(names, t.Name)
	}

	if len(names) > 0 {
		g.L("// 任务名：与业务方法同名，供 Timer / SetTimer 使用。")
		g.L("const (")
		for _, n := range names {
			g.L("\tTask%s = %s", ir.GoIdent(n), quote(n))
		}
		g.L(")")
		g.L("")
	}

	g.L("// Once 返回连接建立后按声明顺序执行一次的任务。")
	g.L("//")
	g.L("// 登录属于这里：它先跑完，周期任务才开始计时。")
	g.L("func (h *Handler) Once() []func(ctx *%s.Context) error {", inter)
	if len(once) == 0 {
		g.L("\treturn nil")
	} else {
		g.L("\treturn []func(ctx *%s.Context) error{", inter)
		for _, r := range once {
			g.L("\t\tfunc(c *%s.Context) error {", inter)
			g.L("\t\t\treturn h.%s(c.Ctx())", r.Name)
			g.L("\t\t},")
		}
		g.L("\t}")
	}
	g.L("}")
	g.L("")
	g.L("// Tasks 返回全部周期任务（含 [[task]] 声明的本地任务）。")
	g.L("func (h *Handler) Tasks() []%s.Task {", inter)
	if len(periodic) == 0 && len(locals) == 0 {
		g.L("\treturn nil")
	} else {
		g.L("\treturn []%s.Task{", inter)
		for _, r := range periodic {
			g.L("\t\t%s.NewTask(Task%s, h.Timer(Task%s), func(c *%s.Context) error {", inter, ir.GoIdent(r.Name), ir.GoIdent(r.Name), inter)
			g.L("\t\t\treturn h.%s(c.Ctx())", r.Name)
			g.L("\t\t}),")
		}
		for _, t := range locals {
			g.L("\t\t%s.NewTask(Task%s, h.Timer(Task%s), func(c *%s.Context) error {", inter, ir.GoIdent(t.Name), ir.GoIdent(t.Name), inter)
			g.L("\t\t\treturn h.%s(c.Ctx())", t.Name)
			g.L("\t\t}),")
		}
		g.L("\t}")
	}
	g.L("}")
	return g.Bytes()
}

// needsTimer 报告是否需要生成 z_timer.go。
func needsTimer(svc ir.Service) bool {
	return len(svc.PeriodicRoutes()) > 0 || len(svc.Tasks) > 0
}

// emitTimerFile 生成 z_timer.go：每个周期任务的默认间隔。
func emitTimerFile(svc ir.Service) ([]byte, error) {
	g := goFileUser("handler")
	g.Use("time")
	g.L("// Timer 返回每个周期任务的默认间隔；0 表示不周期调度。")
	g.L("//")
	g.L("// 默认值来自契约的 interval，业务可在此改造；")
	g.L("// 运行期用 ctx.SetTimer(TaskX, d) 覆盖，d <= 0 恢复这里的值。")
	g.L("func (h *Handler) Timer(task string) time.Duration {")
	g.L("\tswitch task {")
	for _, r := range svc.PeriodicRoutes() {
		g.L("\tcase Task%s:", ir.GoIdent(r.Name))
		g.L("\t\treturn %s", durLit(r.Interval))
	}
	for _, t := range svc.Tasks {
		g.L("\tcase Task%s:", ir.GoIdent(t.Name))
		g.L("\t\treturn %s", durLit(t.Interval))
	}
	g.L("\t}")
	g.L("\treturn 0")
	g.L("}")
	return g.Bytes()
}

// checkIntervalField 校验 interval_from 指向的应答字段存在且为数值。
func checkIntervalField(desc *codec.ProtoDesc, r ir.Route) error {
	if desc == nil {
		return nil
	}
	m, ok := desc.Messages[r.Resp]
	if !ok {
		return fmt.Errorf("[interval_from] %s: 应答消息 %q 不存在", r.Name, r.Resp)
	}
	f, ok := m.Field(r.IntervalFrom)
	if !ok {
		return fmt.Errorf("[interval_from] %s: %s 没有字段 %q -> Hint: 指向周期秒数所在的数值字段",
			r.Name, r.Resp, r.IntervalFrom)
	}
	switch f.Type {
	case "INT32", "SINT32", "SFIXED32", "UINT32", "FIXED32",
		"INT64", "SINT64", "SFIXED64", "UINT64", "FIXED64":
		return nil
	}
	return fmt.Errorf("[interval_from] %s: %s.%s 的类型是 %s，必须是整数（秒）",
		r.Name, r.Resp, r.IntervalFrom, strings.ToLower(f.Type))
}

// intervalRoutes 返回声明了 interval_from 的路由。
func intervalRoutes(svc ir.Service) []ir.Route {
	var out []ir.Route
	for _, r := range svc.Routes {
		if r.IntervalFrom != "" {
			out = append(out, r)
		}
	}
	return out
}

// durLit 把时长写成可读的 time.Duration 表达式。
func durLit(d time.Duration) string {
	for _, u := range []struct {
		unit time.Duration
		name string
	}{{time.Hour, "time.Hour"}, {time.Minute, "time.Minute"}, {time.Second, "time.Second"}, {time.Millisecond, "time.Millisecond"}} {
		if d >= u.unit && d%u.unit == 0 {
			return fmt.Sprintf("%d * %s", int64(d/u.unit), u.name)
		}
	}
	return fmt.Sprintf("time.Duration(%d)", int64(d))
}

// handlerMethods 生成一个业务方法的骨架。
