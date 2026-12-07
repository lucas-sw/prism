package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestReproEnvelopeUnknownKeys 复现：configs/ 布局下 [envelope.fields] 被当成未知键。
func TestReproEnvelopeUnknownKeys(t *testing.T) {
	dir := t.TempDir()
	route := filepath.Join(dir, "opss.toml")
	body := `[prism]
roles = ["client"]
framing = "cmd16"

[envelope]
message = "Packet"
resp_cmd_mask = 0x80
payload_kind = "oneof"

[envelope.fields]
cmd = "command"
req_id = "requestId"
src_term_id = "sourceTerminalId"
dst_term_id = "destinationTerminalId"
payload = "body"
`
	if err := os.WriteFile(route, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	rt, err := loadRouteTable(route)
	t.Logf("err=%v", err)
	if err == nil {
		t.Logf("loaded envelope: %+v", rt.Envelope)
	}
}
