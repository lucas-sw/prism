package main

import (
	"strings"
	"testing"
)

// TestValidateTransportEmpty 验证未配置时放行。
func TestValidateTransportEmpty(t *testing.T) {
	if _, err := validateTransport(transportConfig{}, envelopeConfig{}); err != nil {
		t.Fatalf("未配置不应报错: %v", err)
	}
}

// TestValidateTransportUDP 验证 UDP + 首尾标记配置通过。
func TestValidateTransportUDP(t *testing.T) {
	tc := transportConfig{
		Kind:  "udp",
		Magic: []byte{0xFE},
		Tail:  []byte("RGKA"),
	}
	got, err := validateTransport(tc, envelopeConfig{})
	if err != nil {
		t.Fatalf("不应报错: %v", err)
	}
	if got.Kind != transportUDP {
		t.Fatalf("kind 应为 udp，得到 %q", got.Kind)
	}
	if !transportNeedsDatagram(got) {
		t.Fatal("UDP 应走数据报")
	}
}

// TestValidateTransportBadKind 验证非法 kind 报错。
func TestValidateTransportBadKind(t *testing.T) {
	_, err := validateTransport(transportConfig{Kind: "sctp"}, envelopeConfig{})
	if err == nil {
		t.Fatal("非法 kind 应报错")
	}
	assertFormat(t, err, "[gen:transport]", "无效")
}

// TestValidateTransportCmdInPBWithoutEnvelope 验证命令号在 protobuf 里却没配信封时报错。
func TestValidateTransportCmdInPBWithoutEnvelope(t *testing.T) {
	_, err := validateTransport(transportConfig{CmdInProtobuf: true}, envelopeConfig{})
	if err == nil {
		t.Fatal("缺信封应报错")
	}
	assertFormat(t, err, "[gen:transport]", "未配置 [envelope]")
}

// TestValidateTransportCmdInPBWithEnvelope 验证配了信封时通过。
func TestValidateTransportCmdInPBWithEnvelope(t *testing.T) {
	tc := transportConfig{CmdInProtobuf: true}
	if _, err := validateTransport(tc, envelopeConfig{Message: "Packet"}); err != nil {
		t.Fatalf("配了信封不应报错: %v", err)
	}
}

// TestValidateTransportStripWithoutMarkers 验证 strip 但无标记时报错。
func TestValidateTransportStripWithoutMarkers(t *testing.T) {
	_, err := validateTransport(transportConfig{Kind: "udp", Strip: true}, envelopeConfig{})
	if err == nil {
		t.Fatal("无标记却声明 strip 应报错")
	}
	assertFormat(t, err, "[gen:transport]", "没有配置 magic 或 tail")
}

// TestRenderTransportGenUDP 验证 UDP 外壳生成内容。
func TestRenderTransportGenUDP(t *testing.T) {
	p := &Protocol{Transport: transportConfig{
		Kind: transportUDP, Magic: []byte{0xFE}, Tail: []byte("RGKA"), CmdInProtobuf: true,
	}}
	src := renderTransportGen(p, "opssclient")

	for _, want := range []string{
		"package opssclient",
		"return pnet.UDP{}",
		"Magic: []byte{0xfe}",
		"[]byte{0x52, 0x47, 0x4b, 0x41}",
		"return pframe.WholeBodyFramer{}",
	} {
		if !strings.Contains(src, want) {
			t.Errorf("生成代码缺少 %q", want)
		}
	}
}

// TestRenderTransportGenTCP 验证 TCP 默认外壳。
func TestRenderTransportGenTCP(t *testing.T) {
	p := &Protocol{Transport: transportConfig{Kind: transportTCP}}
	src := renderTransportGen(p, "x")

	if !strings.Contains(src, "return pnet.TCP{}") {
		t.Error("应生成 TCP 传输")
	}
	if !strings.Contains(src, "return pnet.LengthPrefixWirer{}") {
		t.Error("应生成长度前缀外壳")
	}
	if !strings.Contains(src, "return pframe.CmdPrefixFramer{}") {
		t.Error("应生成命令号前缀 Framer")
	}
}
