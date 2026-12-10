package wire

import "fmt"

// 内置线格式的工厂：对应契约里的 codec = "cmd16" / "cmd32"。
//
// 它们只是 LenCmdCodec 的两个预设，说明「内置」并不意味着特殊路径——
// 自定义协议走的是同一个 Codec 接口。
var (
	// Cmd16：[2B BE len][1B cmd][payload]，无关联号槽位。
	Cmd16 = FactoryOf(LenCmdCodec{LenBytes: 2, CmdBytes: 1, BigEndian: true})
	// Cmd32：[4B BE len][2B cmd][4B seq][payload]，可并发多路复用。
	Cmd32 = FactoryOf(LenCmdCodec{LenBytes: 4, CmdBytes: 2, SeqBytes: 4, BigEndian: true})
)

// Framing 按契约里的 framing 名返回工厂。
//
// custom 没有内置实现：外壳由业务提供，因此返回明确错误，
// 让装配层提示「显式给 Blueprint.Wire」而不是静默产出错帧。
func Framing(name string) (CodecFactory, error) {
	switch name {
	case "", "cmd16", "length16":
		return Cmd16, nil
	case "cmd32":
		return Cmd32, nil
	case "custom":
		return nil, fmt.Errorf("prism/wire: framing \"custom\" 需要业务提供 CodecFactory -> Hint: 在 Blueprint.Wire 里注入")
	}
	return nil, fmt.Errorf("prism/wire: 未知 framing %q -> Hint: cmd16 / cmd32 / custom", name)
}
