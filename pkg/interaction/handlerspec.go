package interaction

import (
	"fmt"
	"reflect"

	"google.golang.org/protobuf/proto"
)

// HandlerSpec 声明一条入站处理：命令号 + 期望的消息类型 + 处理函数。
//
// 生成物只填这张表，类型校验、错误语义、分发都由这里统一完成，
// 不再每条路由手写一段闭包。
type HandlerSpec struct {
	// Cmd 是入站命令号。
	Cmd uint32
	// New 构造期望的请求类型（用于运行期类型校验）。
	New func() proto.Message
	// Handle 收到已经校验过类型的请求；返回的 error 会由管线记录。
	Handle func(c *Context, req proto.Message) error
}

// NewHandlers 把声明表装配成命令号分发 map。
func NewHandlers(specs []HandlerSpec) map[uint32]Handler {
	out := make(map[uint32]Handler, len(specs))
	for _, s := range specs {
		s := s
		out[s.Cmd] = func(c *Context) error {
			if s.New != nil {
				want := reflect.TypeOf(s.New())
				if got := reflect.TypeOf(c.Req); got != want {
					return fmt.Errorf("unexpected request for %s: got %v", want, got)
				}
			}
			return s.Handle(c, c.Req)
		}
	}
	return out
}
