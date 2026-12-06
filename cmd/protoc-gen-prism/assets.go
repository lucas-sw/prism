package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// schemaDoc 是 prism_test/schema.json 的结构。
type schemaDoc struct {
	Proto       string          `json:"proto"`
	GeneratedAt string          `json:"generated_at"`
	Source      string          `json:"source"`
	Framing     string          `json:"framing"`
	Roles       []string        `json:"roles"`
	Groups      []string        `json:"groups"`
	Commands    []schemaCommand `json:"commands"`
}

type schemaCommand struct {
	Group      string         `json:"group"`
	Name       string         `json:"name"`
	Initiator  string         `json:"initiator"`
	ReqCmd     uint32         `json:"req_cmd"`
	RespCmd    uint32         `json:"resp_cmd"`
	ReqMsg     string         `json:"req_msg"`
	RespMsg    string         `json:"resp_msg"`
	NoReply    bool           `json:"no_reply"`
	BindField  string         `json:"bind_field,omitempty"`
	SeqField   string         `json:"seq_field,omitempty"`
	PeriodicMs int64          `json:"periodic_ms"`
	ReqFields  []schemaField  `json:"req_fields"`
	RespFields []schemaField  `json:"resp_fields"`
	ExampleReq map[string]any `json:"example_req"`
	ExampleRes map[string]any `json:"example_resp,omitempty"`
}

type schemaField FieldInfo

func renderSchema(p *Protocol) ([]byte, error) {
	doc := schemaDoc{
		Proto:       protoDirName(p.Source),
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Source:      p.Source,
		Framing:     p.Framing,
		Roles:       p.Roles,
		Commands:    []schemaCommand{},
	}
	seen := map[string]struct{}{}
	for _, c := range p.Commands {
		if c.IsReply {
			continue
		}
		if _, ok := seen[c.Group]; !ok && c.Group != "" {
			seen[c.Group] = struct{}{}
			doc.Groups = append(doc.Groups, c.Group)
		}
		cmd := schemaCommand{
			Group:      c.Group,
			Name:       c.Name,
			Initiator:  c.Initiator,
			ReqCmd:     c.Code,
			ReqMsg:     c.Name,
			NoReply:    c.NoReply,
			BindField:  c.Bind,
			SeqField:   c.Seq,
			PeriodicMs: c.Periodic.Milliseconds(),
			ReqFields:  toSchemaFields(c.ReqFields),
			RespFields: toSchemaFields(c.ResFields),
			ExampleReq: exampleOf(c.ReqFields, p.Enums, c.Bind),
		}
		if c.HasReply {
			if reply, ok := p.ReplyOf(c.Code); ok {
				cmd.RespCmd = reply
			}
			cmd.RespMsg = c.ResType
			cmd.ExampleRes = exampleOf(c.ResFields, p.Enums, "")
		}
		doc.Commands = append(doc.Commands, cmd)
	}
	return json.MarshalIndent(doc, "", "  ")
}

func (p *Protocol) ReplyOf(code uint32) (uint32, bool) {
	for _, c := range p.Commands {
		if c.IsReply && c.ReplyOf == code {
			return c.Code, true
		}
	}
	return 0, false
}

func toSchemaFields(fs []FieldInfo) []schemaField {
	out := make([]schemaField, 0, len(fs))
	for _, f := range fs {
		out = append(out, schemaField(f))
	}
	return out
}

func exampleOf(fs []FieldInfo, enums map[string][]EnumValue, bind string) map[string]any {
	m := map[string]any{}
	for _, f := range fs {
		if f.Repeated {
			m[f.JSON] = []any{}
			continue
		}
		switch f.Type {
		case "string":
			if f.Name == "DeviceSN" || f.JSON == bind || f.JSON == "deviceSN" {
				m[f.JSON] = "DEVICE-001"
			} else if f.JSON == "swVersion" {
				m[f.JSON] = "1.0.0"
			} else {
				m[f.JSON] = ""
			}
		case "bool":
			m[f.JSON] = false
		case "enum":
			if vals := enums[f.TypeName]; len(vals) > 0 {
				pick := vals[0].Name
				for _, v := range vals {
					if v.Number != 0 {
						pick = v.Name
						break
					}
				}
				m[f.JSON] = pick
			}
		case "message":
			// 嵌套消息留空，由使用者补
		case "bytes":
			m[f.JSON] = ""
		default:
			m[f.JSON] = 1
		}
	}
	return m
}

// flowDoc 是 prism_test/default.flow.json 的结构。
func renderFlow(p *Protocol) ([]byte, error) {
	stubs := []any{}
	steps := []any{}
	for _, c := range p.Commands {
		if c.IsReply {
			continue
		}
		switch {
		case c.NoReply:
			stubs = append(stubs, map[string]any{"cmd": c.Code, "mode": "drop"})
		case c.Seq != "":
			stubs = append(stubs, map[string]any{"cmd": c.Code, "mode": "reply", "echo_seq": c.Seq})
		default:
			stubs = append(stubs, map[string]any{"cmd": c.Code, "mode": "reply"})
		}

		expect := map[string]any{"no_reply": true}
		if c.HasReply {
			expect = map[string]any{"reply_cmd": replyCode(p, c), "timeout_ms": 1000}
		}
		sample := exampleOf(c.ReqFields, p.Enums, c.Bind)

		switch {
		case c.Seq != "":
			vals := []any{}
			for i := 1; i <= 5; i++ {
				vals = append(vals, i)
			}
			steps = append(steps, map[string]any{
				"type": "concurrent_send", "from": c.Initiator, "cmd": c.Code, "count": 5,
				"payload": sample,
				"seq":     map[string]any{"field": c.Seq, "values": vals},
				"expect":  map[string]any{"reply_cmd": replyCode(p, c), "match": "seq", "all_ok": true},
			})
		default:
			steps = append(steps, map[string]any{
				"type": "send", "from": c.Initiator, "cmd": c.Code,
				"payload": sample, "expect": expect,
			})
		}
	}
	steps = append(steps, map[string]any{"type": "wait", "ms": 200}, map[string]any{
		"type": "assert", "check": "no_error",
	})

	flow := map[string]any{
		"name":     "default",
		"topology": "loopback",
		"setup": map[string]any{
			"client": map[string]any{"device": "TEST-001", "login_cmd": loginCode(p)},
			"server": map[string]any{"addr": "127.0.0.1:0"},
			"stubs":  stubs,
		},
		"steps":    steps,
		"teardown": map[string]any{"stop": []string{"client", "server"}, "clear": []string{"stubs", "ephemeral"}},
	}
	return json.MarshalIndent(flow, "", "  ")
}

// replyCode 返回请求对应的应答号，无应答返回 0。
func replyCode(p *Protocol, c Command) uint32 {
	if r, ok := p.ReplyOf(c.Code); ok {
		return r
	}
	return 0
}

func loginCode(p *Protocol) uint32 {
	if c := bindCommand(p); c != nil {
		return c.Code
	}
	return 0
}

// writeAssets 输出 prism_test/ 下的静态资产。
// schema 每次覆盖；default flow 仅首次创建，避免覆盖用户修改。
func writeAssets(outDir string, p *Protocol) error {
	dir := filepath.Join(outDir, "prism_test")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	schema, err := renderSchema(p)
	if err != nil {
		return err
	}
	flow, err := renderFlow(p)
	if err != nil {
		return err
	}
	base := strings.TrimSuffix(filepath.Base(p.Source), ".proto")
	if err := os.WriteFile(filepath.Join(dir, "z_"+base+"_schema.json"), schema, 0o644); err != nil {
		return fmt.Errorf("schema: %w", err)
	}
	if _, err := WriteSkeleton(filepath.Join(dir, "z_"+base+"_default.flow.json"), flow); err != nil {
		return fmt.Errorf("flow: %w", err)
	}
	return nil
}
