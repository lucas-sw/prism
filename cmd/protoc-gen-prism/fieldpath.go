package main

import (
	"fmt"
	"strings"

	"google.golang.org/protobuf/types/descriptorpb"
)

// 本文件实现「字段路径」：允许 [envelope.fields] 用点分路径指向嵌套字段。
//
//	cmd         = "cmd"            顶层字段
//	req_id      = "header.req_id"  嵌套字段
//
// 生成期沿 descriptor 逐级校验路径存在且叶子类型兼容，
// 生成代码则产出零反射的 pkt.GetHeader().GetReqId() 形式访问。

// fieldPath 是一条解析后的字段路径。
type fieldPath struct {
	Segments []string // 逐级字段名（proto 原始写法）
}

// parseFieldPath 把 "header.req_id" 切成路径段。
func parseFieldPath(raw string) fieldPath {
	parts := strings.Split(raw, ".")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return fieldPath{Segments: out}
}

// String 还原路径写法（用于报错）。
func (p fieldPath) String() string { return strings.Join(p.Segments, ".") }

// IsEmpty 判断路径是否为空。
func (p fieldPath) IsEmpty() bool { return len(p.Segments) == 0 }

// goAccess 生成零反射的访问表达式，如 pkt.GetHeader().GetReqId()。
func (p fieldPath) goAccess(receiver string) string {
	var b strings.Builder
	b.WriteString(receiver)
	for _, seg := range p.Segments {
		fmt.Fprintf(&b, ".Get%s()", goFieldName(seg))
	}
	return b.String()
}

// resolvePath 沿 descriptor 校验路径，返回叶子字段描述。
//
// 中间段必须是 message 类型；任一段不存在或类型不符都在此报错。
func resolvePath(msgName string, msg *descriptorpb.DescriptorProto, path fieldPath,
	msgs map[string]*descriptorpb.DescriptorProto) (*descriptorpb.FieldDescriptorProto, error) {

	if path.IsEmpty() {
		return nil, fmt.Errorf(
			"[gen:envelope] 字段路径为空 -> Hint: 在 [envelope.fields] 中填写字段名或点分路径")
	}

	cur := msg
	curName := msgName
	for i, seg := range path.Segments {
		fd := findFieldByName(cur, seg)
		if fd == nil {
			return nil, fmt.Errorf(
				"[gen:envelope] 消息 %s 中不存在字段 %q -> Hint: 检查 [envelope.fields] 的拼写；嵌套字段用点号，如 header.req_id",
				curName, seg)
		}
		last := i == len(path.Segments)-1
		if last {
			return fd, nil
		}
		// 中间段必须是 message
		if fd.GetType() != descriptorpb.FieldDescriptorProto_TYPE_MESSAGE {
			return nil, fmt.Errorf(
				"[gen:envelope] %s.%s 不是 message 类型（%s），无法继续取 .%s -> Hint: 中间层字段必须是 message",
				curName, seg, protoTypeName(fd.GetType()), path.Segments[i+1])
		}
		next := strings.TrimPrefix(fd.GetTypeName(), ".")
		if idx := strings.LastIndex(next, "."); idx >= 0 {
			next = next[idx+1:]
		}
		m, ok := msgs[next]
		if !ok {
			return nil, fmt.Errorf(
				"[gen:envelope] 无法解析 %s.%s 的消息类型 %q -> Hint: 该类型必须定义在同一 proto 文件中",
				curName, seg, next)
		}
		cur, curName = m, next
	}
	return nil, fmt.Errorf("[gen:envelope] 字段路径 %q 解析失败", path.String())
}

// findFieldByName 在消息中按 proto 字段名查找。
func findFieldByName(md *descriptorpb.DescriptorProto, name string) *descriptorpb.FieldDescriptorProto {
	for _, f := range md.GetField() {
		if f.GetName() == name {
			return f
		}
	}
	return nil
}

// goSet 生成赋值左侧表达式，如 pkt.GetHeader().ReqId。
//
// proto 生成的 message 字段是导出字段，嵌套访问形如 pkt.Header.ReqId；
// 为兼容可能为 nil 的中间层，生成代码会在调用前确保中间层非 nil。
func (p fieldPath) goSet(receiver string) string {
	var b strings.Builder
	b.WriteString(receiver)
	for _, seg := range p.Segments {
		fmt.Fprintf(&b, ".%s", goFieldName(seg))
	}
	return b.String()
}

// goParents 返回路径的各级父前缀，用于生成 nil 保障代码。
func (p fieldPath) goParents() []string {
	if len(p.Segments) <= 1 {
		return nil
	}
	out := make([]string, 0, len(p.Segments)-1)
	for i := 1; i < len(p.Segments); i++ {
		out = append(out, goFieldName(p.Segments[i-1]))
	}
	return out
}

// resolveTypes 返回路径各级（不含叶子）的 message 类型名。
//
// 用于生成中间层初始化代码：&pb.Header{} 这类。
func resolveTypes(msgName string, msg *descriptorpb.DescriptorProto, path fieldPath,
	msgs map[string]*descriptorpb.DescriptorProto) ([]string, error) {

	var out []string
	cur := msg
	curName := msgName
	for i := 0; i < len(path.Segments)-1; i++ {
		seg := path.Segments[i]
		fd := findFieldByName(cur, seg)
		if fd == nil {
			return nil, fmt.Errorf("[gen:envelope] 消息 %s 中不存在字段 %q", curName, seg)
		}
		next := strings.TrimPrefix(fd.GetTypeName(), ".")
		if idx := strings.LastIndex(next, "."); idx >= 0 {
			next = next[idx+1:]
		}
		m, ok := msgs[next]
		if !ok {
			return nil, fmt.Errorf("[gen:envelope] 无法解析消息类型 %q", next)
		}
		out = append(out, next)
		cur, curName = m, next
	}
	return out, nil
}
