package gen

import (
	"fmt"
	"strings"
)

// Route 是生成器需要的全部协议级声明，由 CLI 直接从 configs/ 契约构建。
//
// 它取代了旧版「先把契约合并写成 protocol/<name>/<name>.toml 再交给插件」的
// 跨进程链路：同一份结构体在进程内从 CLI 传到生成器，磁盘上不再有中间文件。
//
// 运行期字段（service/protocol/log/ui）不参与代码生成，故不在本结构里。
type Route struct {
	Roles   []string
	Framing string
	// CacheEnabled / DBEnabled 声明是否生成对应的可选层。
	CacheEnabled bool
	DBEnabled    bool
	DDLDir       string
	Transport    RouteTransport
	Envelope     RouteEnvelope
	Commands     []RouteCommand
}

// RouteTransport 是 [transport] 段的内存形态。
type RouteTransport struct {
	Kind          string
	Magic         []byte
	Tail          []byte
	Strip         bool
	CmdInProtobuf bool
	// StrictLayout 表示协议产物统一落 protocol/<name>/，go_package 必须匹配。
	StrictLayout bool
}

// RouteEnvelope 是 [envelope] 段的内存形态。
type RouteEnvelope struct {
	Message      string
	RespCmdMask  uint32
	PayloadKind  string
	Fields       RouteEnvelopeFields
	BinaryHeader []RouteBinaryHeaderField
	Endian       string
}

// RouteEnvelopeFields 是 [envelope.fields] 段。
type RouteEnvelopeFields struct {
	Cmd       string
	ReqID     string
	SrcTermID string
	DstTermID string
	Code      string
	Payload   string
}

// RouteBinaryHeaderField 是 [[envelope.binary_header]] 的一项。
type RouteBinaryHeaderField struct {
	Field     string
	Type      string
	Value     uint64
	Size      int
	Algorithm string
	Covers    string
}

// RouteCommand 是 [[command]] 的一项。
type RouteCommand struct {
	Group     string
	Initiator string
	ReqCmd    uint32
	ReqMsg    string
	RespCmd   uint32
	RespMsg   string
	NoReply   bool
	BindField string
	SeqField  string
	Periodic  string
}

// toTable 把内存形态转成生成器内部使用的 routeTable。
//
// 这一步纯粹是字段搬家：校验仍由 buildModel / validate 负责，
// 因此非法取值（例如 framing 不支持的写法）依然在生成期报错。
func (r *Route) toTable() *routeTable {
	rt := &routeTable{}
	rt.Prism.Roles = append([]string(nil), r.Roles...)
	rt.Prism.Framing = r.Framing
	rt.Cache.Enabled = r.CacheEnabled
	rt.DB.Enabled = r.DBEnabled
	rt.DB.DDLDir = r.DDLDir
	rt.Transport = transportConfig{
		Kind:          r.Transport.Kind,
		Magic:         append([]byte(nil), r.Transport.Magic...),
		Tail:          append([]byte(nil), r.Transport.Tail...),
		Strip:         r.Transport.Strip,
		CmdInProtobuf: r.Transport.CmdInProtobuf,
		StrictLayout:  r.Transport.StrictLayout,
	}
	rt.Envelope = envelopeConfig{
		Message:     r.Envelope.Message,
		RespCmdMask: r.Envelope.RespCmdMask,
		PayloadKind: r.Envelope.PayloadKind,
		Endian:      r.Envelope.Endian,
		Fields: envelopeFieldMap{
			Cmd:       r.Envelope.Fields.Cmd,
			ReqID:     r.Envelope.Fields.ReqID,
			SrcTermID: r.Envelope.Fields.SrcTermID,
			DstTermID: r.Envelope.Fields.DstTermID,
			Code:      r.Envelope.Fields.Code,
			Payload:   r.Envelope.Fields.Payload,
		},
	}
	for _, f := range r.Envelope.BinaryHeader {
		rt.Envelope.BinaryHeader = append(rt.Envelope.BinaryHeader, binaryHeaderField{
			Field:     f.Field,
			Type:      f.Type,
			Value:     f.Value,
			Size:      f.Size,
			Algorithm: f.Algorithm,
			Covers:    f.Covers,
		})
	}
	for _, c := range r.Commands {
		rt.Command = append(rt.Command, routeConfig{
			Group:     c.Group,
			Initiator: c.Initiator,
			ReqCmd:    c.ReqCmd,
			ReqMsg:    c.ReqMsg,
			RespCmd:   c.RespCmd,
			RespMsg:   c.RespMsg,
			NoReply:   c.NoReply,
			BindField: c.BindField,
			SeqField:  c.SeqField,
			Periodic:  c.Periodic,
		})
	}
	return rt
}

// checkRoute 在进入生成前做最小自检，避免把 CLI 的编程错误变成难懂的报错。
//
// 逐条命令的字段校验仍由 model.go 的 validateRoute(routeConfig) 负责。
func checkRoute(r *Route) error {
	if r == nil {
		return fmt.Errorf("prism/gen: route 为空 -> Hint: 检查 configs/ 契约是否被正确加载")
	}
	if len(r.Roles) == 0 {
		return fmt.Errorf("prism/gen: roles 为空 -> Hint: 确认 configs/<group>/ 下存在 .server.toml 或 .client.toml")
	}
	for _, role := range r.Roles {
		if role != "server" && role != "client" {
			return fmt.Errorf("prism/gen: 非法 role %q -> Hint: 只能是 server 或 client（由契约 type 或文件名推导）", role)
		}
	}
	if len(r.Commands) == 0 {
		return fmt.Errorf("prism/gen: 没有任何 [[command]] -> Hint: 在 configs/<group>/<group>.{server,client}.toml 里声明命令表")
	}
	for i, c := range r.Commands {
		if strings.TrimSpace(c.Group) == "" {
			return fmt.Errorf("prism/gen: 第 %d 条命令缺少 group -> Hint: group = \"<service 名>\"", i+1)
		}
		if c.ReqMsg == "" {
			return fmt.Errorf("prism/gen: 第 %d 条命令缺少 req_msg -> Hint: req_msg = \"<消息名>\"", i+1)
		}
	}
	return nil
}
