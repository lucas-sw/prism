package gen

import (
	"fmt"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

func unmarshalDescriptorSet(data []byte) (*descriptorpb.FileDescriptorSet, error) {
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &fds); err != nil {
		return nil, err
	}
	return &fds, nil
}

// Command 是一条命令的生成模型。
type Command struct {
	Name      string
	Code      uint32
	Initiator string
	ReplyOf   uint32
	NoReply   bool
	Group     string
	Bind      string
	Seq       string
	SeqField  int
	Periodic  time.Duration

	GoName  string
	ReqType string
	ResType string

	ReqFields []FieldInfo
	ResFields []FieldInfo

	HasReply bool
	IsReply  bool
}

// isRuntimeKey 判断该键是否属于运行时段（由 pkg/assembly 消费）。
func isRuntimeKey(k string) bool {
	for _, p := range []string{"service", "protocol", "log", "ui"} {
		if k == p || strings.HasPrefix(k, p+".") {
			return true
		}
	}
	return false
}

// defaultDDLDir 返回 ddl 目录名，空时用 "ddl"。
func defaultDDLDir(v string) string {
	if v == "" {
		return "ddl"
	}
	return v
}

// FieldInfo 描述一个消息字段，供 schema.json 使用。
type FieldInfo struct {
	Name     string `json:"name"`
	JSON     string `json:"json"`
	Type     string `json:"type"`                // scalar | enum | message | map
	TypeName string `json:"type_name,omitempty"` // enum / message 的 proto 全名
	Repeated bool   `json:"repeated"`
	Number   int32  `json:"number"`
	// GoType 是该字段在 .pb.go 里的 Go 类型写法（不含包名前缀），
	// 用于生成与调用方完全一致的 service 签名，例如 Task、[]*Task、map[string]string。
	GoType string `json:"go_type,omitempty"`
}

// EnumValue 是枚举的一项取值。
type EnumValue struct {
	Name   string
	Number int32
}

// Protocol 是一份协议的生成模型。
type Protocol struct {
	// CacheEnabled 表示本次生成需要产出 cache 层并注入 handler。
	CacheEnabled bool
	// DBEnabled 表示本次生成需要产出 ddl/db 层并注入 p。
	DBEnabled bool
	// DDLDir 是 ddl 目录名，默认 "ddl"。
	DDLDir  string
	Source  string
	Roles   []string
	Framing string
	// Syntax 是 .proto 首行声明的语法版本（proto3 为默认）。生成器只支持 >= proto3。
	Syntax string

	PkgName string
	PkgPath string

	Commands []Command
	byCode   map[uint32]*Command

	// Enums 记录枚举名 -> 取值（按声明顺序）。
	Enums map[string][]EnumValue

	// Envelope 是已校验通过的信封配置；Message 为空表示不启用信封适配。
	Envelope envelopeConfig
	// Messages 记录 message 名 -> descriptor，供 [envelope] 校验使用。
	Messages map[string]*descriptorpb.DescriptorProto
	// Transport 是已校验的传输外壳声明。
	Transport transportConfig
}

func (p *Protocol) byCodeOf(code uint32) *Command {
	if p.byCode == nil {
		p.byCode = make(map[uint32]*Command, len(p.Commands))
		for i := range p.Commands {
			p.byCode[p.Commands[i].Code] = &p.Commands[i]
		}
	}
	return p.byCode[code]
}

// ProtoTOMLPath 返回协议 TOML 的路径（与 proto 同目录同名）。
func (p *Protocol) ProtoTOMLPath() string {
	return strings.TrimSuffix(p.Source, ".proto") + ".toml"
}

func (p *Protocol) directionOf(c Command, role string) string {
	switch {
	case !c.IsReply && c.Initiator == role:
		return "out-initiate"
	case !c.IsReply:
		return "in-request"
	case c.Initiator == role:
		return "out-reply"
	default:
		return "in-reply"
	}
}

func (p *Protocol) groups(role string) []string {
	set := map[string]struct{}{}
	for _, c := range p.Commands {
		if c.Group == "" {
			continue
		}
		switch p.directionOf(c, role) {
		case "out-initiate", "in-request":
			set[c.Group] = struct{}{}
		}
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	sort.Strings(out)
	return out
}

func (p *Protocol) commandsFor(role, direction, group string) []Command {
	var out []Command
	for _, c := range p.Commands {
		if c.Group != group || p.directionOf(c, role) != direction {
			continue
		}
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Code < out[j].Code })
	return out
}

// ---------------------------------------------------------------------------
// ceis.toml：生成期协议路由表
// ---------------------------------------------------------------------------

// routeTable 是生成期协议路由表（<svc>.toml）。
//
// 只承载「影响代码生成」的键：运行期参数一律放在工程根的 prism.toml，
// 由生成代码读取，不在协议契约里重复声明。
type routeTable struct {
	Prism struct {
		Roles   []string `toml:"roles"`
		Framing string   `toml:"framing"`
	} `toml:"prism"`
	Command []routeConfig `toml:"command"`
	// Cache 只声明是否生成 cache 层；分片数/TTL/上限等参数属运行期，
	// 统一在工程根 prism.toml 的 [cache] 段配置。
	Cache struct {
		Enabled bool `toml:"enabled"`
	} `toml:"cache"`
	// DB 声明是否生成数据层。pkg/db 尚未落地，启用会在生成期被拒绝。
	DB struct {
		Enabled bool   `toml:"enabled"`
		DDLDir  string `toml:"ddl_dir"`
	} `toml:"db"`
	// Transport 是底层传输外壳声明。
	Transport transportConfig `toml:"transport"`
	// Envelope 是可选的信封适配声明。
	// Message 非空时生成零反射的 EnvelopeCodec；为空表示使用内置 DefaultHeaderCodec。
	Envelope envelopeConfig `toml:"envelope"`
}

// envelopeConfig 是 [envelope] 段。
type envelopeConfig struct {
	Message     string `toml:"message"`
	RespCmdMask uint32 `toml:"resp_cmd_mask"`
	// PayloadKind 声明载荷形态：bytes（默认）| message | oneof | none。
	PayloadKind string           `toml:"payload_kind"`
	Fields      envelopeFieldMap `toml:"fields"`
	// BinaryHeader 非空时改用「二进制头」模式：
	// 头由 [[envelope.binary_header]] 逐字段描述，而非 protobuf 消息。
	BinaryHeader []binaryHeaderField `toml:"binary_header"`
	// Endian 是大端（be，默认）或小端（le）。
	Endian string `toml:"endian"`
	// ReqIDKind 记录关联号字段的实际类型（校验期写入）：
	// "" 或 "int" 表示整型，"string" 表示字符串。
	ReqIDKind string `toml:"-"`
	// CmdKind 记录命令号字段的实际类型类别：uint32 | enum | int32 | uint64 | int64。
	CmdKind string `toml:"-"`
	// CmdGoType 是命令号字段的 Go 类型名（enum 时为枚举类型名）。
	CmdGoType string `toml:"-"`
	// MessagePkg 是生成的包别名，供类型转换使用。
	MessagePkg string `toml:"-"`
}

// transportConfig 是 [transport] 段：描述底层传输外壳。
//
// 不填则沿用 [prism].framing 声明的既有外壳（长度前缀 + cmd 首字节）。
type transportConfig struct {
	// Kind 是 tcp | udp。UDP 为一报文一帧。
	Kind string `toml:"kind"`
	// Magic 是报文首部固定字节（如 DCPS UDP 的 0xFE）。
	Magic []byte `toml:"magic"`
	// Tail 是报文尾部固定字节（如 "RGKA"）。
	Tail []byte `toml:"tail"`
	// Strip 表示交付上层前剥掉首尾标记。
	Strip bool `toml:"strip"`
	// CmdInProtobuf 表示命令号在 protobuf 字段里，而非帧首字节。
	CmdInProtobuf bool `toml:"cmd_in_protobuf"`
	// StrictLayout 表示协议产物统一落 protocol/<name>/，
	// 因此 go_package 必须与之匹配。由 CLI 在 configs 模式写入。
	StrictLayout bool `toml:"strict_layout"`
}

// binaryHeaderField 描述二进制头中的一个字段。
//
// 字段按声明顺序紧凑排列；类型决定宽度。校验类字段（crc/checksum）
// 不写入 Envelope.Header，只在编解码时计算与验证。
type binaryHeaderField struct {
	// Field 是逻辑含义：magic|cmd|req_id|is_resp|src_term_id|dst_term_id|code|
	// length|crc|reserved。
	Field string `toml:"field"`
	// Type 是宽度与语义：u8|u16|u32|u64|i32|bytes。
	Type string `toml:"type"`
	// Value 仅 magic/reserved 使用：期望的固定值。
	Value uint64 `toml:"value"`
	// Size 仅 bytes 类型使用：占用字节数。
	Size int `toml:"size"`
	// Algorithm 仅 crc 使用：crc16-modbus|crc16-ccitt|crc32-ieee|sum8。
	Algorithm string `toml:"algorithm"`
	// Covers 仅 crc 使用：full（默认，含头）| payload。
	Covers string `toml:"covers"`
}

// envelopeFieldMap 是 [envelope.fields] 段：
// 描述业务信封（如 protobuf Packet）各字段的实际名称。
type envelopeFieldMap struct {
	Cmd       string `toml:"cmd"`
	ReqID     string `toml:"req_id"`
	SrcTermID string `toml:"src_term_id"`
	DstTermID string `toml:"dst_term_id"`
	Code      string `toml:"code"`
	Payload   string `toml:"payload"`
}

type routeConfig struct {
	Group     string `toml:"group"`
	Initiator string `toml:"initiator"`
	ReqCmd    uint32 `toml:"req_cmd"`
	ReqMsg    string `toml:"req_msg"`
	RespCmd   uint32 `toml:"resp_cmd"`
	RespMsg   string `toml:"resp_msg"`
	NoReply   bool   `toml:"no_reply"`
	BindField string `toml:"bind_field"`
	SeqField  string `toml:"seq_field"`
	Periodic  string `toml:"periodic"`
}

// validGroupName 判断 group 名是否合法。
//
// group 就是用户的 service 名，不做白名单限制——用户定义是什么就是什么。
// 只要求能构成合法的 Go 包名：小写字母、数字、下划线，且不以数字开头。
func validGroupName(name string) bool {
	if name == "" {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
			if i == 0 {
				return false
			}
		case r == '_':
		default:
			return false
		}
	}
	return true
}

func loadRouteTable(path string) (*routeTable, error) {
	var rt routeTable
	md, err := toml.DecodeFile(path, &rt)
	if err != nil {
		return nil, fmt.Errorf("prism/gen: config %s: %w", path, err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		keys := make([]string, 0, len(und))
		for _, k := range und {
			// 同一份 TOML 也承载运行时段，生成器忽略它们
			if isRuntimeKey(k.String()) {
				continue
			}
			keys = append(keys, k.String())
		}
		if len(keys) > 0 {
			return nil, unknownKeysError(path, keys)
		}
	}
	return &rt, nil
}

// ---------------------------------------------------------------------------
// 构建模型：TOML 声明 + 描述符校验
// ---------------------------------------------------------------------------

func buildModel(fds *descriptorpb.FileDescriptorSet, cfg *routeTable) (*Protocol, error) {
	if len(cfg.Prism.Roles) == 0 {
		return nil, fmt.Errorf("prism/gen: protocol.roles is required")
	}
	if cfg.Prism.Framing == "" {
		cfg.Prism.Framing = "cmd16"
	}
	if cfg.Prism.Framing != "cmd16" {
		return nil, fmt.Errorf("prism/gen: framing %q not implemented (only cmd16)", cfg.Prism.Framing)
	}
	if len(cfg.Command) == 0 {
		return nil, fmt.Errorf("prism/gen: no [[command]] declared")
	}

	fd, msgs, err := pickFile(fds, cfg)
	if err != nil {
		return nil, err
	}
	// map 字段在 descriptor 里是合成消息（Options.map_entry），
	// 单独建索引后才能还原成 map<K,V> 的 Go 类型。
	// 注意：合成消息是嵌套类型，必须按全名索引（NotifyReq.ParamsEntry），
	// 只遍历顶层 message 会漏掉它们，map 字段就会退化成 []*XxxEntry。
	// 合成消息是「嵌套类型」，不在 msgs（只含顶层）里，必须从 descriptor 递归收集。
	mapEntries := make(map[string]*descriptorpb.DescriptorProto)
	for _, m := range fd.GetMessageType() {
		collectMapEntries("", m, mapEntries)
	}
	// 严格校验只在 configs 模式（协议产物落 protocol/<name>/）下生效；
	// 旧 apps/ 布局保持原行为，避免破坏既有工程。
	pkgPath, pkgName, err := parseGoPackage(fd.GetOptions().GetGoPackage(), fd.GetName(), cfg.Transport.StrictLayout)
	if err != nil {
		return nil, err
	}

	enums := collectEnums(fd)
	p := &Protocol{
		Syntax:       fd.GetSyntax(),
		CacheEnabled: cfg.Cache.Enabled,
		DBEnabled:    cfg.DB.Enabled,
		DDLDir:       defaultDDLDir(cfg.DB.DDLDir),
		Enums:        enums,
		Messages:     msgs,
		Envelope:     cfg.Envelope,
		Transport:    cfg.Transport,
		Source:       fd.GetName(),
		Roles:        cfg.Prism.Roles,
		Framing:      cfg.Prism.Framing,
		PkgName:      pkgName,
		PkgPath:      pkgPath,
	}

	seenReq := map[uint32]string{}
	seenResp := map[uint32]string{}
	for _, rc := range cfg.Command {
		if err := validateRoute(rc); err != nil {
			return nil, err
		}
		reqMd, ok := msgs[rc.ReqMsg]
		if !ok {
			return nil, fmt.Errorf("prism/gen: req_msg %q not found in %s", rc.ReqMsg, fd.GetName())
		}
		if prev, dup := seenReq[rc.ReqCmd]; dup {
			return nil, fmt.Errorf("prism/gen: duplicate req_cmd 0x%02X (%s and %s)", rc.ReqCmd, prev, rc.ReqMsg)
		}
		seenReq[rc.ReqCmd] = rc.ReqMsg

		seqField, seqKind := -1, descriptorpb.FieldDescriptorProto_TYPE_INT32
		if rc.SeqField != "" {
			n, kind, err := fieldOf(reqMd, rc.SeqField, "seq_field")
			if err != nil {
				return nil, fmt.Errorf("prism/gen: %s.%s: %w", rc.ReqMsg, rc.SeqField, err)
			}
			if !isIntKind(kind) {
				return nil, fmt.Errorf("prism/gen: %s.%s: seq_field must be integer, got %s", rc.ReqMsg, rc.SeqField, kind)
			}
			seqField, seqKind = n, kind
		}
		if rc.BindField != "" {
			_, kind, err := fieldOf(reqMd, rc.BindField, "bind_field")
			if err != nil {
				return nil, fmt.Errorf("prism/gen: %s.%s: %w", rc.ReqMsg, rc.BindField, err)
			}
			if kind != descriptorpb.FieldDescriptorProto_TYPE_STRING {
				return nil, fmt.Errorf("prism/gen: %s.%s: bind_field must be string, got %s", rc.ReqMsg, rc.BindField, kind)
			}
		}

		var period time.Duration
		if rc.Periodic != "" {
			period, err = time.ParseDuration(rc.Periodic)
			if err != nil {
				return nil, fmt.Errorf("prism/gen: %s periodic %q: %w", rc.ReqMsg, rc.Periodic, err)
			}
			if period <= 0 {
				return nil, fmt.Errorf("prism/gen: %s periodic must be positive", rc.ReqMsg)
			}
		}

		req := Command{
			Name:      exportMsgName(rc.ReqMsg),
			Code:      rc.ReqCmd,
			Initiator: rc.Initiator,
			NoReply:   rc.NoReply,
			Group:     rc.Group,
			Bind:      rc.BindField,
			Seq:       rc.SeqField,
			SeqField:  seqField,
			Periodic:  period,
			GoName:    exportMsgName(rc.ReqMsg),
			ReqType:   exportMsgName(rc.ReqMsg),
			ReqFields: fieldsOf(reqMd, enums, mapEntries),
		}
		p.Commands = append(p.Commands, req)
		reqIdx := len(p.Commands) - 1

		if rc.RespMsg == "" {
			continue
		}
		respMd, ok := msgs[rc.RespMsg]
		if !ok {
			return nil, fmt.Errorf("prism/gen: resp_msg %q not found in %s", rc.RespMsg, fd.GetName())
		}
		if prev, dup := seenResp[rc.RespCmd]; dup {
			return nil, fmt.Errorf("prism/gen: duplicate resp_cmd 0x%02X (%s and %s)", rc.RespCmd, prev, rc.RespMsg)
		}
		seenResp[rc.RespCmd] = rc.RespMsg

		if rc.SeqField != "" {
			n, kind, err := fieldOf(respMd, rc.SeqField, "seq_field")
			if err != nil {
				return nil, fmt.Errorf("prism/gen: %s.%s: %w", rc.RespMsg, rc.SeqField, err)
			}
			if kind != seqKind {
				return nil, fmt.Errorf("prism/gen: seq_field %q type mismatch: %s=%s, %s=%s",
					rc.SeqField, rc.ReqMsg, seqKind, rc.RespMsg, kind)
			}
			_ = n
		}

		resp := Command{
			Name:      exportMsgName(rc.RespMsg),
			Code:      rc.RespCmd,
			Initiator: opposite(rc.Initiator),
			ReplyOf:   rc.ReqCmd,
			Group:     rc.Group,
			Seq:       rc.SeqField,
			SeqField:  seqField,
			GoName:    exportMsgName(rc.RespMsg),
			ReqType:   exportMsgName(rc.RespMsg),
			ResFields: fieldsOf(respMd, enums, mapEntries),
			IsReply:   true,
		}
		p.Commands[reqIdx].ResFields = fieldsOf(respMd, enums, mapEntries)
		p.Commands = append(p.Commands, resp)
		p.Commands[reqIdx].HasReply = true
		p.Commands[reqIdx].ResType = resp.Name
	}

	// 请求号与应答号不得相交
	for code, name := range seenResp {
		if reqName, clash := seenReq[code]; clash {
			return nil, fmt.Errorf("prism/gen: code 0x%02X used by both req %q and resp %q", code, reqName, name)
		}
	}

	sort.Slice(p.Commands, func(i, j int) bool { return p.Commands[i].Code < p.Commands[j].Code })
	return p, nil
}

func validateRoute(rc routeConfig) error {
	if !validGroupName(rc.Group) {
		return fmt.Errorf("[gen:group] %q 不是合法的 group 名 -> Hint: 只用小写字母、数字、下划线，且以字母开头（如 session、telemetry、my_service）", rc.Group)
	}
	if rc.Initiator != "client" && rc.Initiator != "server" {
		return fmt.Errorf("prism/gen: initiator must be client or server, got %q", rc.Initiator)
	}
	if rc.ReqMsg == "" {
		return fmt.Errorf("prism/gen: req_msg is required")
	}
	if rc.NoReply {
		if rc.RespCmd != 0 || rc.RespMsg != "" {
			return fmt.Errorf("prism/gen: %s declares no_reply but also a response", rc.ReqMsg)
		}
		return nil
	}
	if rc.RespCmd == 0 || rc.RespMsg == "" {
		return fmt.Errorf("prism/gen: %s must declare resp_cmd and resp_msg, or set no_reply", rc.ReqMsg)
	}
	return nil
}

func opposite(initiator string) string {
	if initiator == "client" {
		return "server"
	}
	return "client"
}

// pickFile 按第一条 req_msg 定位协议文件；具体缺失的消息在构建时逐条报错。
func pickFile(fds *descriptorpb.FileDescriptorSet, cfg *routeTable) (*descriptorpb.FileDescriptorProto, map[string]*descriptorpb.DescriptorProto, error) {
	first := cfg.Command[0].ReqMsg
	for _, fd := range fds.File {
		msgs := make(map[string]*descriptorpb.DescriptorProto, len(fd.MessageType))
		for _, m := range fd.MessageType {
			msgs[m.GetName()] = m
		}
		if _, found := msgs[first]; found {
			return fd, msgs, nil
		}
	}
	return nil, nil, fmt.Errorf("prism/gen: req_msg %q not found in any proto file", first)
}

func fieldOf(md *descriptorpb.DescriptorProto, name, what string) (int, descriptorpb.FieldDescriptorProto_Type, error) {
	for _, f := range md.GetField() {
		if f.GetName() == name {
			return int(f.GetNumber()), f.GetType(), nil
		}
	}
	return 0, 0, fmt.Errorf("%s %q not found", what, name)
}

func isIntKind(t descriptorpb.FieldDescriptorProto_Type) bool {
	switch t {
	case descriptorpb.FieldDescriptorProto_TYPE_INT32,
		descriptorpb.FieldDescriptorProto_TYPE_INT64,
		descriptorpb.FieldDescriptorProto_TYPE_UINT32,
		descriptorpb.FieldDescriptorProto_TYPE_UINT64,
		descriptorpb.FieldDescriptorProto_TYPE_SINT32,
		descriptorpb.FieldDescriptorProto_TYPE_SINT64,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED32,
		descriptorpb.FieldDescriptorProto_TYPE_FIXED64:
		return true
	}
	return false
}

// exportMsgName 把 proto 消息名转成 Go 导出名（loginReqDCPS -> LoginReqDCPS）。
func exportMsgName(name string) string {
	if name == "" {
		return ""
	}
	parts := strings.Split(name, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "")
}

func splitGoPackage(gp string) (pathPart, name string) {
	if gp == "" {
		return "", ""
	}
	if i := strings.LastIndex(gp, ";"); i >= 0 {
		return gp[:i], gp[i+1:]
	}
	return gp, path.Base(gp)
}

// collectEnums 收集文件级与消息内嵌枚举的取值名。
func collectEnums(fd *descriptorpb.FileDescriptorProto) map[string][]EnumValue {
	out := map[string][]EnumValue{}
	add := func(name string, vals []EnumValue) { out[name] = vals }
	var walk func(prefix string, msgs []*descriptorpb.DescriptorProto)
	walk = func(prefix string, msgs []*descriptorpb.DescriptorProto) {
		for _, m := range msgs {
			full := prefix + m.GetName()
			for _, e := range m.GetEnumType() {
				vals := make([]EnumValue, 0, len(e.GetValue()))
				for _, v := range e.GetValue() {
					vals = append(vals, EnumValue{Name: v.GetName(), Number: v.GetNumber()})
				}
				add(full+"."+e.GetName(), vals)
			}
			walk(full+".", m.GetNestedType())
		}
	}
	prefix := fd.GetPackage()
	if prefix != "" {
		prefix += "."
	}
	for _, e := range fd.GetEnumType() {
		vals := make([]EnumValue, 0, len(e.GetValue()))
		for _, v := range e.GetValue() {
			vals = append(vals, EnumValue{Name: v.GetName(), Number: v.GetNumber()})
		}
		add(prefix+e.GetName(), vals)
	}
	walk(prefix, fd.GetMessageType())
	return out
}

func fieldsOf(md *descriptorpb.DescriptorProto, enums map[string][]EnumValue, mapEntries map[string]*descriptorpb.DescriptorProto) []FieldInfo {
	out := make([]FieldInfo, 0, len(md.GetField()))
	for _, f := range md.GetField() {
		fi := FieldInfo{
			Name:     goFieldName(f.GetName()),
			JSON:     f.GetJsonName(),
			Repeated: f.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED,
			Number:   f.GetNumber(),
		}
		switch f.GetType() {
		case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE:
			fi.Type, fi.TypeName = "message", strings.TrimPrefix(f.GetTypeName(), ".")
			// map 字段在 descriptor 里表现为 repeated 合成消息（Options.map_entry）。
			// 索引键是 descriptor 里的全名（不带前导点），与 fi.TypeName 同形。
			if entry := lookupMapEntry(mapEntries, fi.TypeName); entry != nil {
				fi.Type, fi.Repeated = "map", false
				fi.GoType = mapGoType(entry)
			}
		case descriptorpb.FieldDescriptorProto_TYPE_ENUM:
			fi.Type, fi.TypeName = "enum", strings.TrimPrefix(f.GetTypeName(), ".")
		default:
			fi.Type = strings.ToLower(strings.TrimPrefix(f.GetType().String(), "TYPE_"))
		}
		if fi.GoType == "" {
			fi.GoType = fieldGoType(fi)
		}
		_ = enums
		out = append(out, fi)
	}
	return out
}

// lookupMapEntry 按全名查找 map_entry 合成消息；未命中返回 nil。
func lookupMapEntry(entries map[string]*descriptorpb.DescriptorProto, fullName string) *descriptorpb.DescriptorProto {
	e, ok := entries[fullName]
	if !ok || !e.GetOptions().GetMapEntry() {
		return nil
	}
	return e
}

// collectMapEntries 递归收集 message 及其嵌套类型里的 map_entry 合成消息。
func collectMapEntries(prefix string, m *descriptorpb.DescriptorProto, out map[string]*descriptorpb.DescriptorProto) {
	full := m.GetName()
	if prefix != "" {
		full = prefix + "." + m.GetName()
	}
	if m.GetOptions().GetMapEntry() {
		out[full] = m
	}
	for _, nested := range m.GetNestedType() {
		collectMapEntries(full, nested, out)
	}
}

// fieldGoType 给出字段在 .pb.go 里的类型写法（不含包名）。
//
// 与 protoc-gen-go 的映射保持一致：enum 用枚举类型名而非 int32，
// message 用指针，repeated 加 []。
func fieldGoType(fi FieldInfo) string {
	base := ""
	switch fi.Type {
	case "enum":
		base = lastElem(fi.TypeName)
	case "message":
		base = "*" + lastElem(fi.TypeName)
	case "double", "float":
		base = "float64"
		if fi.Type == "float" {
			base = "float32"
		}
	case "int32", "sint32", "sfixed32":
		base = "int32"
	case "int64", "sint64", "sfixed64":
		base = "int64"
	case "uint32", "fixed32":
		base = "uint32"
	case "uint64", "fixed64":
		base = "uint64"
	case "bool":
		base = "bool"
	case "bytes":
		base = "[]byte"
	default:
		base = "string"
	}
	if fi.Repeated {
		return "[]" + base
	}
	return base
}

// mapGoType 由合成 map_entry 消息推出 map<K,V> 的 Go 类型写法。
func mapGoType(entry *descriptorpb.DescriptorProto) string {
	var k, v string
	for _, f := range entry.GetField() {
		var fi FieldInfo
		switch f.GetType() {
		case descriptorpb.FieldDescriptorProto_TYPE_MESSAGE:
			fi = FieldInfo{Type: "message", TypeName: strings.TrimPrefix(f.GetTypeName(), ".")}
		case descriptorpb.FieldDescriptorProto_TYPE_ENUM:
			fi = FieldInfo{Type: "enum", TypeName: strings.TrimPrefix(f.GetTypeName(), ".")}
		default:
			fi = FieldInfo{Type: strings.ToLower(strings.TrimPrefix(f.GetType().String(), "TYPE_"))}
		}
		switch f.GetNumber() {
		case 1:
			k = fieldGoType(fi)
		case 2:
			v = fieldGoType(fi)
		}
	}
	return "map[" + k + "]" + v
}

// lastElem 取 proto 全名的最后一段（a.b.Phase -> Phase）。
func lastElem(name string) string {
	if i := strings.LastIndex(name, "."); i >= 0 {
		return name[i+1:]
	}
	return name
}

func goFieldName(s string) string {
	parts := strings.Split(s, "_")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + p[1:]
	}
	return strings.Join(parts, "")
}

// parseGoPackage 解析并校验 option go_package。
//
// 必须满足两点，否则生成的代码会落到错误目录或产生同目录双 package：
//
//  1. 显式写出包名（"path;name"），否则 protoc-gen-go 用目录名，
//     与 prism 生成的胶水包名不一致，编译报「found packages x and xpb」；
//  2. 路径末段必须是 protocol/<名字>，否则 .pb.go 与胶水落在不同目录，
//     编译报「undefined: LoginReq」。
//
// 两者都在生成前拦住，避免产出一堆无法编译的文件。
func parseGoPackage(gp, protoFile string, strict bool) (pathPart, name string, err error) {
	if gp == "" {
		return "", "", fmt.Errorf(
			"[gen:proto] %s 缺少 option go_package -> Hint: 加上 option go_package = \"<module>/protocol/<name>;<name>pb\"",
			protoFile)
	}

	pathPart, name = splitGoPackage(gp)
	if !strict {
		return pathPart, name, nil
	}
	if !strings.Contains(gp, ";") || name == "" {
		return "", "", fmt.Errorf(
			"[gen:proto] %s 的 go_package 未显式指定包名: %q -> Hint: 写成 \"<路径>;<包名>\"，例如 \"example.com/x/protocol/dev;devpb\"（缺少包名时 protoc-gen-go 会用目录名，与生成的胶水包冲突）",
			protoFile, gp)
	}

	// 路径必须是 .../protocol/<name>
	elems := strings.Split(strings.Trim(pathPart, "/"), "/")
	if len(elems) < 2 || elems[len(elems)-2] != "protocol" {
		return "", "", fmt.Errorf(
			"[gen:proto] %s 的 go_package 路径为 %q，必须以 /protocol/<名字> 结尾 -> Hint: 协议产物统一落在 protocol/<name>/，例如 \"example.com/x/protocol/dev;devpb\"",
			protoFile, pathPart)
	}
	return pathPart, name, nil
}
