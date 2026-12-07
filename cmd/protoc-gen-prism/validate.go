package main

import (
	"fmt"
	"strings"
)

// validate 执行四项编译期阻断校验。
func validate(p *Protocol) error {
	if len(p.Roles) == 0 {
		return fmt.Errorf("%s: protocol.roles is empty", p.Source)
	}

	seen := make(map[uint32]string, len(p.Commands))
	msgOwner := make(map[string]uint32, len(p.Commands))
	for _, c := range p.Commands {
		// 0. cmd16 分帧只有 1 字节命令号，超出会被 byte(cmd) 静默截断，
		//    必须在生成期拦住（例如 0x100 会变成 0x00）。
		if c.Code > 0xFF {
			return fmt.Errorf("%s: code 0x%X for %s exceeds framing %q limit (0x00-0xFF)",
				p.Source, c.Code, c.Name, p.Framing)
		}

		// 1. code 重复
		if prev, dup := seen[c.Code]; dup {
			return fmt.Errorf("%s: duplicate code 0x%02X (%s and %s)", p.Source, c.Code, prev, c.Name)
		}
		seen[c.Code] = c.Name

		// 2. 同一消息名不得出现在多条命令中（会生成冲突的常量与方法）
		if owner, dup := msgOwner[c.Name]; dup {
			return fmt.Errorf("%s: message %q is reused by command 0x%02X (already used by 0x%02X)",
				p.Source, c.Name, c.Code, owner)
		}
		msgOwner[c.Name] = c.Code

		// 3. 应答号允许共用：暂不区分，由业务自行保证语义
	}

	for _, c := range p.Commands {
		// 3. no_reply 命令不得存在应答消息
		if c.NoReply && c.HasReply {
			return fmt.Errorf("%s: %s is no_reply but has a reply message", p.Source, c.Name)
		}
		// 4. 同组应答方向矛盾：应答的发起方必须与被应答命令相反
		if c.IsReply {
			req := p.byCodeOf(c.ReplyOf)
			if req == nil {
				return fmt.Errorf("%s: %s replies to unknown code 0x%02X", p.Source, c.Name, c.ReplyOf)
			}
			if c.Group == req.Group && c.Initiator == req.Initiator {
				return fmt.Errorf("%s: group %q reply direction conflict: %s and %s share initiator %q",
					p.Source, c.Group, req.Name, c.Name, c.Initiator)
			}
			if req.NoReply {
				return fmt.Errorf("%s: %s is no_reply but has reply %s", p.Source, req.Name, c.Name)
			}
		}
	}
	if err := validateMinimalUnit(p); err != nil {
		return err
	}
	// 信封配置：protobuf 头（message + fields）或二进制头（binary_header）二选一。
	ec, err := validateEnvelope(p.Envelope, p.Messages)
	if err != nil {
		return err
	}
	ec, err = validateBinaryHeader(ec)
	if err != nil {
		return err
	}
	p.Envelope = ec

	// 传输外壳：与信封联合校验（命令号在 protobuf 里时必须配信封）。
	tc, err := validateTransport(p.Transport, ec)
	if err != nil {
		return err
	}
	p.Transport = tc
	return nil
}

// validateMinimalUnit 校验协议是否满足「最小运行单元」规范。
//
// server 端必须能绑定对端身份，因此要求恰好一条登录命令（带 bind_field），
// 且它必须由 client 发起。缺少时不能生成工程——否则会产出引用
// LoginCmd/BindKey 但符号不存在的代码，错误被推迟到编译期且难以定位。
func validateMinimalUnit(p *Protocol) error {
	if err := requireProto3(p.Syntax); err != nil {
		return fmt.Errorf("%s: %w", p.Source, err)
	}

	// periodic 与角色无关：只校验「周期任务只能由 client 发起」。
	// 生成期仅在 role == "client" 时装配周期任务，写在 server 发起命令上会静默失效。
	for _, c := range p.Commands {
		if c.Periodic > 0 && !c.IsReply && c.Initiator != "client" {
			return fmt.Errorf("[gen:minimal-unit] %s: 命令 %s 声明了 periodic 但 initiator=%s -> Hint: 周期任务只能由 client 发起，改为 initiator = \"client\" 或删除 periodic",
				p.Source, c.Name, c.Initiator)
		}
	}

	if !hasRole(p.Roles, "server") {
		return nil
	}

	var binds []string
	for _, c := range p.Commands {
		if c.Bind == "" {
			continue
		}
		if c.Initiator != "client" {
			return fmt.Errorf("[gen:minimal-unit] %s: 命令 %s 声明了 bind_field 但 initiator=%s -> Hint: 登录绑定只能由 client 发起，改为 initiator = \"client\"",
				p.Source, c.Name, c.Initiator)
		}
		binds = append(binds, c.Name)
	}

	switch len(binds) {
	case 0:
		return fmt.Errorf("[gen:minimal-unit] %s: 声明了 server 角色但没有 bind_field，无法绑定对端身份 -> Hint: 给登录命令加 bind_field = \"<LoginReq 中的 string 字段>\"",
			p.Source)
	case 1:
		return nil
	default:
		return fmt.Errorf("[gen:minimal-unit] %s: 有 %d 条命令声明了 bind_field（%s）-> Hint: 只保留一条登录命令的 bind_field，其余删除",
			p.Source, len(binds), strings.Join(binds, ", "))
	}
}

// hasRole 判断角色列表中是否包含指定角色。
func hasRole(roles []string, want string) bool {
	for _, r := range roles {
		if r == want {
			return true
		}
	}
	return false
}

// 版本下限：仓库只声明「至少需要什么」，不锁定上限。
// 用户的 Go / protoc 可以更新，只要不低于这里的最小值即可。
const (
	// supportedSyntax 是生成器唯一支持的 proto 语法。
	//
	// 这不是「版本下限」：proto2 与 proto3 是两套不同的语义模型——
	// proto2 的标量字段带 presence，Go 类型为 *string / *bool；
	// proto3 默认标量无 presence，Go 类型为 string / bool。
	// 生成代码按 proto3 语义直接取值，对 proto2 产物无法编译。
	supportedSyntax = "proto3"
)

// requireProto3 校验协议语法；生成器只支持 proto3（语义差异，非版本高低）。
//
// 选择 proto3 作为下限的原因：proto2 的标量字段是指针（*string / *bool），
// 而生成代码按 proto3 语义直接取值，会产生编译错误。
func requireProto3(syntax string) error {
	switch syntax {
	case "proto3":
		return nil
	case "", "proto2":
		// protobuf 规范：descriptor 中 syntax 为空即 proto2（proto3 会显式写 "proto3"）。
		return fmt.Errorf("[gen:syntax] proto2 不受支持 -> Hint: 将文件首行改为 syntax = \"proto3\"，并把 required/optional 改为普通字段（proto3 默认 optional 语义）")
	default:
		return fmt.Errorf("[gen:syntax] 不支持的 proto 语法 %q -> Hint: 使用 syntax = \"proto3\"（框架只支持 proto3 语义）", syntax)
	}
}

// knownKeys 是各 TOML 段允许的键集合，用于给出拼写建议。
var knownKeys = map[string][]string{
	"": {"prism", "service", "protocol", "log", "cache", "db", "command", "envelope", "transport"},
	// 生成期只认影响代码生成的键；运行期参数放工程根 prism.toml。
	"prism":   {"roles", "framing"},
	"service": {"role", "addr"},
	"cache":   {"enabled"},
	"db":      {"enabled", "ddl_dir"},
	"command": {"group", "initiator", "req_cmd", "req_msg", "resp_cmd", "resp_msg", "no_reply", "bind_field", "seq_field", "periodic"},
	// 生成期只认影响代码生成的键；运行期参数放工程根 prism.toml。
	"envelope":        {"message", "resp_cmd_mask", "payload_kind", "fields", "binary_header", "endian"},
	"envelope.fields": {"cmd", "req_id", "src_term_id", "dst_term_id", "code", "payload"},
	"transport":       {"kind", "magic", "tail", "strip", "cmd_in_protobuf", "strict_layout"},
}

// suggestKey 在候选集中找与输入最接近的键（编辑距离 <= 2）。
func suggestKey(want string, candidates []string) string {
	best, bestDist := "", 3
	for _, c := range candidates {
		if d := editDistance(want, c); d < bestDist {
			best, bestDist = c, d
		}
	}
	return best
}

// editDistance 计算两个字符串的 Levenshtein 距离。
func editDistance(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

// min3 返回三个整数的最小值。
func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// unknownKeysError 构造带拼写建议的未知键错误。
func unknownKeysError(path string, keys []string) error {
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		section, leaf := splitKey(k)
		if s := suggestKey(leaf, knownKeys[section]); s != "" {
			parts = append(parts, fmt.Sprintf("%s（是否想写 %s.%s？）", k, section, s))
			continue
		}
		parts = append(parts, k)
	}
	return fmt.Errorf("[gen:config] %s 中存在未知键: %s -> Hint: 检查拼写；运行期字段请放在根 prism.toml",
		path, strings.Join(parts, ", "))
}

// splitKey 把 "prism.frameing" 拆成 ("prism", "frameing")；无段时 section 为空。
func splitKey(k string) (section, leaf string) {
	if i := strings.LastIndex(k, "."); i >= 0 {
		return k[:i], k[i+1:]
	}
	return "", k
}
