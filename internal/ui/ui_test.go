package ui

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	"google.golang.org/protobuf/types/known/wrapperspb"
)

var errBoom = errors.New("boom")

func TestUIStateRecordSnapshot(t *testing.T) {
	st := newUIState()
	st.periodic = map[uint32]time.Duration{0x03: 2 * time.Second}

	st.record(interaction.Event{Dir: "in", Cmd: 0x03, Msg: "hb", ClientID: "D1", Dur: time.Millisecond})
	st.record(interaction.Event{Dir: "in", Cmd: 0x03, Msg: "hb", ClientID: "D1", Dur: time.Millisecond})
	st.record(interaction.Event{Dir: "in", Cmd: 0x07, Msg: "apps", ClientID: "D2", Dur: 2 * time.Millisecond})
	st.record(interaction.Event{Dir: "out", Cmd: 0x87, Msg: "appsAns", ClientID: "D2", Dur: 3 * time.Millisecond, Err: errBoom})

	st.mu.Lock()
	if len(st.events) != 4 {
		t.Fatalf("events = %d", len(st.events))
	}
	if st.counters[0x87].Errors != 1 {
		t.Fatalf("errors = %d", st.counters[0x87].Errors)
	}
	if st.devices["D1"].Beats != 2 || st.devices["D2"].Frames != 2 {
		t.Fatalf("devices = %+v", st.devices)
	}
	st.mu.Unlock()

	pi := &Server{
		state: st,
		log:   slog.Default(),
		opts: Options{
			App:     "svc",
			Role:    "server",
			Groups:  map[uint32]string{0x03: "session", 0x07: "telemetry"},
			Meta:    map[uint32]interaction.CommandMeta{0x03: {Group: "session", Periodic: time.Second}},
			Peers:   func() int { return 1 },
			Devices: func() []string { return []string{"D1", "D2"} },
		},
	}
	snap := pi.snapshot()
	if snap.Peers != 1 || len(snap.Devices) != 2 || len(snap.Counters) != 3 {
		t.Fatalf("snapshot = %+v", snap)
	}
	if len(snap.Pulse) != 1 || snap.Pulse[0].BPM == 0 {
		t.Fatalf("pulse = %+v", snap.Pulse)
	}
	if len(snap.Meta) != 1 || snap.Meta[0].Group != "session" {
		t.Fatalf("meta = %+v", snap.Meta)
	}
}

func TestUIDropClient(t *testing.T) {
	st := newUIState()
	st.record(interaction.Event{Dir: "in", Cmd: 1, ClientID: "A"})
	st.record(interaction.Event{Dir: "in", Cmd: 1, ClientID: "B"})
	st.dropDevice("A")
	st.mu.Lock()
	defer st.mu.Unlock()
	if _, ok := st.devices["A"]; ok {
		t.Fatal("device A should be removed")
	}
	if len(st.events) != 2 {
		t.Fatalf("frames should be kept as history, got %d", len(st.events))
	}
}

func TestUIRoutes(t *testing.T) {
	pi := &Server{state: newUIState(), log: slog.Default(), opts: Options{App: "svc"}}
	h := pi.routes()

	rr := httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "PRISM") {
		t.Fatalf("index: %d", rr.Code)
	}

	rr = httptest.NewRecorder()
	h.ServeHTTP(rr, httptest.NewRequest("GET", "/api/state", nil))
	if rr.Code != 200 {
		t.Fatalf("api: %d", rr.Code)
	}
	var snap uiSnapshot
	if err := json.Unmarshal(rr.Body.Bytes(), &snap); err != nil {
		t.Fatal(err)
	}
	if snap.App != "svc" {
		t.Fatalf("app = %q", snap.App)
	}
}

func TestCompactBody(t *testing.T) {
	if got := compactBody(wrapperspb.String("hi")); !strings.Contains(got, `"hi"`) && !strings.Contains(got, "hi") {
		t.Fatalf("compactBody = %q", got)
	}
	long := strings.Repeat("x", 400)
	if got := compactBody(wrapperspb.String(long)); len(got) > 340 || !strings.HasSuffix(got, "…") {
		t.Fatalf("truncate len = %d", len(got))
	}
}

func TestUIDeviceDropNil(t *testing.T) {
	var u *Server
	u.DropClient("x") // 不应 panic
}
