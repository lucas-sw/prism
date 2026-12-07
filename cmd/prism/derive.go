package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"
)

// 本文件实现「从 .proto 自动生成命令表」。
//
// 用户只维护三件事：
//
//	configs/<group>/<group>.proto        消息定义
//	configs/<group>/<group>.server.toml  server 端 app 配置
//	configs/<group>/<group>.client.toml  client 端 app 配置
//
// 命令（命令号、group、方向、应答配对、bind 字段）不由用户书写，
// 而是按下面的规则从 proto 派生，保证「消息即契约」。

// protoMessage 是从 descriptor 提取的 message 摘要。
type protoMessage struct {
	Name   string
	Fields []string // 字段名（proto 原始写法）
}

// deriveCommands 按规则从消息列表生成命令。
//
// 配对规则：
//   - 名字以 Req 结尾的 message 作为请求，去掉 Req 加 Ans 作为应答；
//   - 找不到对应应答时，视为单向命令（no_reply）。
//
// 命令号规则：
//   - 按 message 声明顺序，第 N 个请求（从 1 起）：
//     req_cmd = 0x{N-1}，resp_cmd = 0x{80+N-1}；
//   - 最多 128 对，超出即报错（1 字节命令号）。
//
// 其余默认值：
//   - group     = proto 文件名（即用户的 service 名）
//   - initiator = client
//   - 名字含 Login 的请求自动作为 bind 命令，bind_field 取首个 string 字段
func deriveCommands(msgs []protoMessage, group string) ([]commandSpec, error) {
	byName := map[string]protoMessage{}
	for _, m := range msgs {
		byName[m.Name] = m
	}

	var out []commandSpec
	n := 0
	for _, m := range msgs {
		if !strings.HasSuffix(m.Name, "Req") {
			continue // 应答与纯数据 message 跳过
		}
		if n >= 0x80 {
			return nil, fmt.Errorf("[gen:derive] %s: 请求数超过 128，命令号不足以分配 -> Hint: 拆分协议", group)
		}
		reqCode := uint32(n)
		cmd := commandSpec{
			Group:     group,
			Initiator: "client",
			ReqCmd:    reqCode,
			ReqMsg:    m.Name,
		}

		// 登录命令：首个 string 字段作为绑定身份。
		if strings.Contains(m.Name, "Login") {
			for _, f := range m.Fields {
				cmd.BindField = f
				break
			}
		}

		// 配对应答
		if _, ok := byName[strings.TrimSuffix(m.Name, "Req")+"Ans"]; ok {
			cmd.RespCmd = 0x80 + reqCode
			cmd.RespMsg = strings.TrimSuffix(m.Name, "Req") + "Ans"
		} else {
			cmd.NoReply = true
		}

		out = append(out, cmd)
		n++
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("[gen:derive] %s: proto 中没有任何 *Req 消息 -> Hint: 定义形如 ReportReq 的请求消息", group)
	}
	return out, nil
}

// validateDerived 检查派生结果是否满足最小运行单元。
//
// 与生成器侧的 validateMinimalUnit 一致：server 端必须有且仅有一条 bind 命令。
func validateDerived(cmds []commandSpec, protoName string) error {
	var binds int
	for _, c := range cmds {
		if c.BindField != "" {
			binds++
		}
	}
	if binds == 0 {
		return fmt.Errorf("[gen:derive] %s: 没有可绑定身份的命令 -> Hint: 定义形如 LoginReq 的请求消息，并包含一个 string 字段", protoName)
	}
	if binds > 1 {
		return fmt.Errorf("[gen:derive] %s: 有 %d 条命令可作为登录绑定 -> Hint: 只保留一条名字含 Login 的请求", protoName, binds)
	}
	return nil
}

// readProtoMessages 用 protoc 解析 .proto，提取 message 名与字段名。
//
// 复用生成期同一条 descriptor 链路，避免另写一套 proto 解析器。
func readProtoMessages(protoFile string) ([]protoMessage, error) {
	descPath, err := protocDescriptor(protoFile)
	if err != nil {
		return nil, err
	}
	defer removeFile(descPath)

	data, err := os.ReadFile(descPath)
	if err != nil {
		return nil, fmt.Errorf("[gen:derive] 读取 descriptor 失败: %w", err)
	}
	var fds descriptorpb.FileDescriptorSet
	if err := proto.Unmarshal(data, &fds); err != nil {
		return nil, fmt.Errorf("[gen:derive] 解析 descriptor 失败: %w", err)
	}

	var out []protoMessage
	for _, fd := range fds.GetFile() {
		for _, m := range fd.GetMessageType() {
			pm := protoMessage{Name: m.GetName()}
			for _, f := range m.GetField() {
				if f.GetType() == descriptorpb.FieldDescriptorProto_TYPE_STRING {
					pm.Fields = append(pm.Fields, f.GetName())
				}
			}
			out = append(out, pm)
		}
	}
	return out, nil
}

// protocDescriptor 生成 .proto 的 descriptor 临时文件。
func protocDescriptor(protoFile string) (string, error) {
	path := filepath.Join(os.TempDir(), fmt.Sprintf("prism-derive-%d.desc", os.Getpid()))
	args := []string{
		"-I", filepath.Dir(protoFile),
		"--descriptor_set_out=" + path,
		"--include_imports",
		protoFile,
	}
	if err := runCmd("protoc", args...); err != nil {
		return "", fmt.Errorf("[gen:derive] protoc: %w", err)
	}
	return path, nil
}

// removeFile 删除临时文件，忽略错误。
func removeFile(path string) { _ = os.Remove(path) }
