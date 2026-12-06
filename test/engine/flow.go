package engine

import (
	"encoding/json"
	"fmt"
	"os"
)

// Flow 是一份可编排的验收流程。
type Flow struct {
	Name     string `json:"name"`
	Topology string `json:"topology"` // loopback | server_only | client_only
	Steps    []Step `json:"steps"`
}

// Step 是流程中的一步。
type Step struct {
	At      float64        `json:"at"`     // 相对开始的秒数
	Do      string         `json:"do"`     // login|send|remote|wait|assert|stop
	From    string         `json:"from"`   // client|server（send/remote）
	Cmd     string         `json:"cmd"`    // 消息名，如 "HeartbeatReq"
	Repeat  string         `json:"repeat"` // 周期，如 "3s"
	Payload map[string]any `json:"payload"`
	Expect  *Expect        `json:"expect"`
	What    string         `json:"what"` // assert 的检查项
	Min     *float64       `json:"min"`
	Max     *float64       `json:"max"`
	Note    string         `json:"note"`
}

// Expect 是发送步骤的期望。
type Expect struct {
	Reply   bool    `json:"reply"`   // 期望有应答
	Timeout float64 `json:"timeout"` // 秒
	NoReply bool    `json:"no_reply"`
}

// LoadFlow 读取并校验 Flow JSON。
func LoadFlow(path string) (*Flow, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f Flow
	if err := json.Unmarshal(data, &f); err != nil {
		return nil, fmt.Errorf("flow %s: %w", path, err)
	}
	if f.Name == "" {
		f.Name = "unnamed"
	}
	if f.Topology == "" {
		f.Topology = "loopback"
	}
	if err := f.validate(); err != nil {
		return nil, fmt.Errorf("flow %s: %w", path, err)
	}
	return &f, nil
}

var validDo = map[string]bool{
	"login": true, "send": true, "remote": true,
	"wait": true, "assert": true, "stop": true,
}

func (f *Flow) validate() error {
	switch f.Topology {
	case "loopback", "server_only", "client_only":
	default:
		return fmt.Errorf("topology %q 不支持（loopback|server_only|client_only）", f.Topology)
	}
	if len(f.Steps) == 0 {
		return fmt.Errorf("没有任何步骤")
	}
	for i, s := range f.Steps {
		if !validDo[s.Do] {
			return fmt.Errorf("步骤 %d: 未知动作 %q", i, s.Do)
		}
		switch s.Do {
		case "send", "remote":
			if s.Cmd == "" {
				return fmt.Errorf("步骤 %d: send/remote 必须指定 cmd", i)
			}
			if s.From != "client" && s.From != "server" {
				return fmt.Errorf("步骤 %d: from 必须是 client 或 server", i)
			}
			if s.From == "server" && f.Topology == "server_only" {
				return fmt.Errorf("步骤 %d: 只有服务端时无法由服务端下发", i)
			}
			if s.From == "client" && f.Topology == "client_only" {
				return fmt.Errorf("步骤 %d: 只有客户端时无法由客户端发起", i)
			}
		case "assert":
			if s.What == "" {
				return fmt.Errorf("步骤 %d: assert 必须指定 what", i)
			}
		}
	}
	return nil
}

// TotalSteps 返回步骤数。
func (f *Flow) TotalSteps() int { return len(f.Steps) }
