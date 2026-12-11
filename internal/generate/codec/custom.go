package codec

import (
	"fmt"

	"github.com/lucas-sw/prism/internal/generate/codegen"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// Custom 是「业务自写帧编解码」驱动。
//
// 它把整个帧格式的控制权交给业务文件：
//
//	[codec]
//	type = "custom"
//	file = "ciss_codec.go"     # 相对契约目录
//
// 业务文件实现：
//
//	func FrameCodec(p *session.Peer) session.WireCodec
//
// 生成器只负责两件事：把 WireCodec 注入 Blueprint、把帧边界交给
// WholeBodyFramer。头格式、加密、尾部校验、按对端的密钥状态都在业务侧。
//
// 与内置驱动的区别：custom 把「整帧 = 头部 + protobuf 载荷」的头部解析
// 交给业务，但命令分发与应答配对仍由框架负责。
type Custom struct{}

// Name 实现 Driver。
func (Custom) Name() string { return "custom" }

// Validate 实现 Driver。
func (Custom) Validate(opts map[string]any, _ *ProtoDesc, _ []ir.Route) error {
	file, _ := opts["file"].(string)
	if file == "" {
		return fmt.Errorf("[codec:custom] 缺少 [codec] file -> Hint: 指向实现 FrameCodec(*session.Peer) session.WireCodec 的业务文件")
	}
	for k := range opts {
		switch k {
		case "file":
		case "type":
		default:
			return fmt.Errorf("[codec:custom] 不支持的参数 %q -> Hint: 只接受 file", k)
		}
	}
	return nil
}

// Emit 实现 Driver：命令表与其它驱动一致，帧格式交给业务 WireCodec。
func (Custom) Emit(g *codegen.GoFile, s ir.Service) error {
	emitTables(g, s, "custom")
	return nil
}

func init() { register(Custom{}) }
