package main

import (
	"fmt"
)

// 本文件处理 [transport] 段：底层传输外壳与命令号定位方式。
//
// DCPS 的两种外壳：
//
//	UDP: magic 0xFE | uint16(le) len | Packet | "RGKA"
//	TCP: 0x23 0x23 | uint16(le) len | Packet | uint32(le) CRC32
//
// 共同点：整帧就是一个 protobuf Packet，命令号在 Packet.command 字段里，
// 不在帧首字节——因此不能用 CmdPrefixFramer。

// 传输类型。
const (
	transportTCP = "tcp"
	transportUDP = "udp"
)

// validateTransport 校验 [transport] 段并返回规范化结果。
func validateTransport(tc transportConfig, ec envelopeConfig) (transportConfig, error) {
	if tc.Kind == "" && len(tc.Magic) == 0 && len(tc.Tail) == 0 && !tc.CmdInProtobuf {
		return tc, nil // 未配置，沿用既有外壳
	}

	switch tc.Kind {
	case "":
		tc.Kind = transportTCP
	case transportTCP, transportUDP:
	default:
		return tc, fmt.Errorf(
			"[gen:transport] kind = %q 无效 -> Hint: 取值 tcp 或 udp", tc.Kind)
	}

	// 命令号在 protobuf 里，意味着整帧就是一个消息：
	// 必须配置 [envelope]，否则框架无从得知去哪里读命令号。
	if tc.CmdInProtobuf && ec.Message == "" && len(ec.BinaryHeader) == 0 {
		return tc, fmt.Errorf(
			"[gen:transport] cmd_in_protobuf = true 但未配置 [envelope] -> Hint: 需要 [envelope].message 指明承载命令号的消息")
	}

	// 首尾标记不能同时为空却声明 strip。
	if tc.Strip && len(tc.Magic) == 0 && len(tc.Tail) == 0 {
		return tc, fmt.Errorf(
			"[gen:transport] strip = true 但没有配置 magic 或 tail -> Hint: 没有可剥离的标记，去掉 strip")
	}
	return tc, nil
}

// transportNeedsDatagram 判断该配置是否需要数据报式收发。
func transportNeedsDatagram(tc transportConfig) bool {
	return tc.Kind == transportUDP
}
