package emitter

// 本文件生成路由方法签名与任务方法签名。

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/ir"
)

func handlerMethods(r ir.Route, kind ir.Kind, role ir.Role, id bindIdentity, hasID bool) string {
	var b strings.Builder
	switch kind {
	case ir.KindHandle:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：在此写业务）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n",
			r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n")
		fmt.Fprintf(&b, "\treturn &pb.%s{}, nil\n}\n\n", ir.GoIdent(r.Resp))
	case ir.KindNotify:
		fmt.Fprintf(&b, "// %s 处理 %s（骨架：只收不回）。\n", r.Name, r.Req)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) error {\n",
			r.Name, ir.GoIdent(r.Req))
		fmt.Fprintf(&b, "\t_ = ctx\n\t_ = req\n\treturn nil\n}\n\n")
	case ir.KindOnce, ir.KindPeriodic:
		when := "在连接建立后调用一次"
		if r.Kind == ir.KindPeriodic {
			when = "按 Timer 的周期调用"
		}
		fmt.Fprintf(&b, "// %s 由框架%s（骨架：构造报文并调用 h.Session.Send）。\n", r.Name, when)
		fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context) error {\n", r.Name)
		fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	case ir.KindEmit:
		// 按需推送：框架不调度，只提供一个签名统一的发送入口。
		fmt.Fprintf(&b, "// %s 由业务按需推送（kind = emit，框架不会主动调用）。\n", r.Name)
		fmt.Fprintf(&b, "//\n")
		// 服务端有 N 条连接，「发给谁」必须显式给，不能像客户端那样隐式用本端连接：
		// 客户端只有一条连接，服务端没有「本端连接」这个概念。
		server := role == ir.RoleServer
		// 服务端 + bind：目标参数用 bind 字段的类型与名字；
		// 否则沿用字符串 clientID。
		targetName, targetType := "clientID", "string"
		if server && hasID {
			targetName, targetType = id.Single, id.GoType
		}
		if server {
			fmt.Fprintf(&b, "// %s 是目标设备（契约 bind = %q）；跨服务调用（public）时也由调用方指定。\n", targetName, id.Field)
		}
		if r.Resp == "" {
			if server && hasID {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, %s %s, req *pb.%s) error {\n",
					r.Name, targetName, targetType, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, []%s{%s}, pb.Cmd%s, req)\n}\n\n", targetType, targetName, ir.GoIdent(r.Name))
			} else if server {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, clientID string, req *pb.%s) error {\n",
					r.Name, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, clientID, pb.Cmd%s, req)\n}\n\n", ir.GoIdent(r.Name))
			} else {
				fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) error {\n",
					r.Name, ir.GoIdent(r.Req))
				fmt.Fprintf(&b, "\treturn h.Session.SendNoReply(ctx, pb.Cmd%s, req)\n}\n\n", ir.GoIdent(r.Name))
			}
			return b.String()
		}
		if server && hasID {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, %s %s, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, targetName, targetType, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		} else if server {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, clientID string, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		} else {
			fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context, req *pb.%s) (*pb.%s, error) {\n",
				r.Name, ir.GoIdent(r.Req), ir.GoIdent(r.Resp))
		}
		fmt.Fprintf(&b, "\tans := &pb.%s{}\n", ir.GoIdent(r.Resp))
		if server && hasID {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, []%s{%s}, pb.Cmd%s, req, ans); err != nil {\n", targetType, targetName, ir.GoIdent(r.Name))
		} else if server {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, clientID, pb.Cmd%s, req, ans); err != nil {\n", ir.GoIdent(r.Name))
		} else {
			fmt.Fprintf(&b, "\tif err := h.Session.Send(ctx, pb.Cmd%s, req, ans); err != nil {\n", ir.GoIdent(r.Name))
		}
		fmt.Fprintf(&b, "\t\treturn nil, err\n\t}\n\treturn ans, nil\n}\n\n")
	}
	return b.String()
}

// taskMethod 生成一个本地周期任务的骨架。
func taskMethod(t ir.LocalTask) string {
	var b strings.Builder
	fmt.Fprintf(&b, "// %s 是本地周期任务（骨架：不绑报文，只吃上下文）。\n", t.Name)
	fmt.Fprintf(&b, "func (h *Handler) %s(ctx context.Context) error {\n", t.Name)
	fmt.Fprintf(&b, "\t_ = ctx\n\treturn nil\n}\n\n")
	return b.String()
}

// emitAPI 生成 services/<svc>/api.go：对外契约。
//
// 有 public 路由时是每次覆盖的纯生成物（带生成器头）；
// 没有时只铺一次骨架，之后归业务（不带头）。
