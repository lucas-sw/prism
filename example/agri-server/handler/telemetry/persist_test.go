package telemetry_test

import (
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"example.com/agri-pb/agri"
	appdb "example.com/agri-server/db"
	appddl "example.com/agri-server/ddl"
	"example.com/agri-server/handler/telemetry"
	appp "example.com/agri-server/p"
	pkgdb "github.com/lucas-sw/prism/pkg/db"
	"github.com/lucas-sw/prism/pkg/interaction"
)

// TestPersistence 验证遥测 handler 真的把采样与告警落库。
func TestPersistence(t *testing.T) {
	ctx := context.Background()
	raw, err := pkgdb.Open(filepath.Join(t.TempDir(), "agri.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = raw.Close() }()
	if err := raw.Migrate(ctx, appddl.FS); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	store := appdb.New(raw)
	// 测试直接注入 p 层，避免依赖完整运行时
	appp.DB = store
	appp.Log = slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))

	h := telemetry.New()
	h.Init()

	ic := interaction.NewContext(ctx, nil, "NODE-T", 0x10, 1, nil)

	// 采样落库
	ans, err := h.SampleReq(ic, &agri.SampleReq{
		NodeId: "NODE-T", TempC: 31.5, Humidity: 0.5, SoilMoisture: 0.2,
		LightLux: 1000, Co2Ppm: 800,
		SampledAt: &agri.Timestamp{Millis: 1700000000000},
	})
	if err != nil {
		t.Fatalf("SampleReq: %v", err)
	}
	if ans.GetAction() != "irrigate" {
		t.Fatalf("土壤过干应建议灌溉，实际 %q", ans.GetAction())
	}
	if n, _ := store.Samples.Query().Count(ctx); n != 1 {
		t.Fatalf("samples 行数 = %d", n)
	}

	// 告警落库
	if err := h.AlarmReq(ic, &agri.AlarmReq{
		NodeId: "NODE-T", Code: "SOIL_DRY", Level: "WARN",
		Value: 0.2, HappenedAt: &agri.Timestamp{Millis: 1700000000001},
	}); err != nil {
		t.Fatalf("AlarmReq: %v", err)
	}
	if n, _ := store.Alarms.Query().Count(ctx); n != 1 {
		t.Fatalf("alarms 行数 = %d", n)
	}

	// 落库内容正确性
	rows, err := store.Samples.Query().
		Where(appdb.SamplesCol.NodeId.Eq("NODE-T")).
		All(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].Co2Ppm != 800 || rows[0].SampledAtMs != 1700000000000 {
		t.Fatalf("采样内容不符: %+v", rows)
	}
}
