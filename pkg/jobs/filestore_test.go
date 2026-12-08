package jobs_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/lucas-sw/prism/pkg/interaction"
	"github.com/lucas-sw/prism/pkg/jobs"
)

// TestFileStoreRoundTrip 验证落盘/读取/删除，以及落盘后的临时文件不残留。
func TestFileStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	st, err := jobs.NewFileStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	j := interaction.Job{ID: "ota-1", Kind: "ota", Owner: "DEV-1", State: []byte("offset=4096"), Updated: time.Now()}
	if err := st.Save(ctx, j); err != nil {
		t.Fatal(err)
	}

	// 不应留下 .tmp。
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".tmp" {
			t.Fatalf("残留临时文件: %s", e.Name())
		}
	}

	got, skipped, err := st.LoadWithStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if skipped != 0 || len(got) != 1 || got[0].ID != "ota-1" || string(got[0].State) != "offset=4096" {
		t.Fatalf("Load 结果不符: %+v skipped=%d", got, skipped)
	}

	if err := st.Delete(ctx, "ota-1"); err != nil {
		t.Fatal(err)
	}
	if again, _ := st.Load(ctx); len(again) != 0 {
		t.Fatalf("删除后应为空，实际 %+v", again)
	}
}

// TestFileStoreSkipsCorrupt 验证损坏文件不阻塞其它任务，但计数可见。
func TestFileStoreSkipsCorrupt(t *testing.T) {
	dir := t.TempDir()
	st, _ := jobs.NewFileStore(dir)
	ctx := context.Background()
	_ = st.Save(ctx, interaction.Job{ID: "good", Kind: "ota"})
	if err := os.WriteFile(filepath.Join(dir, "bad.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}

	jobsGot, skipped, err := st.LoadWithStats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(jobsGot) != 1 || skipped != 1 {
		t.Fatalf("应读到 1 条、跳过 1 条，实际 %d/%d", len(jobsGot), skipped)
	}
}
