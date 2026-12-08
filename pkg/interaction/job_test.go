package interaction_test

import (
	"context"
	"errors"
	"testing"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// otaJob 模拟 OTA 续传：记录 Resume 收到的进度。
type otaJob struct {
	seen  []interaction.Job
	fail  bool
	doneX map[string]bool
}

func (o *otaJob) Kind() string { return "ota" }

func (o *otaJob) Resume(_ context.Context, j interaction.Job) error {
	o.seen = append(o.seen, j)
	if o.fail {
		return errors.New("temporarily unavailable")
	}
	return nil
}

// TestJobResumeStartup 验证「启动扫一次」：成功的任务被删除，失败/无处理器的保留。
func TestJobResumeStartup(t *testing.T) {
	store := interaction.NewMemoryJobStore()
	ctx := context.Background()
	_ = store.Save(ctx, interaction.Job{ID: "ota-1", Kind: "ota", State: []byte("offset=4096")})
	_ = store.Save(ctx, interaction.Job{ID: "ota-2", Kind: "ota", State: []byte("offset=0")})
	_ = store.Save(ctx, interaction.Job{ID: "unknown-1", Kind: "no-handler"})

	h := &otaJob{}
	runner, err := interaction.NewJobRunner(store, h)
	if err != nil {
		t.Fatal(err)
	}

	done, pending, err := runner.TryResume(ctx, "")
	if err != nil {
		t.Fatal(err)
	}
	if done != 2 || pending != 1 {
		t.Fatalf("done=%d pending=%d，期望 2/1", done, pending)
	}
	if len(h.seen) != 2 {
		t.Fatalf("应收到 2 条任务，实际 %d", len(h.seen))
	}
	// 已完成的被删除，只剩没有处理器的那条。
	jobs, _ := store.Load(ctx)
	if len(jobs) != 1 || jobs[0].ID != "unknown-1" {
		t.Fatalf("剩余任务不符: %+v", jobs)
	}
}

// TestJobResumeOnLoginFiltersOwner 验证「登录扫一次」按设备过滤。
func TestJobResumeOnLoginFiltersOwner(t *testing.T) {
	store := interaction.NewMemoryJobStore()
	ctx := context.Background()
	_ = store.Save(ctx, interaction.Job{ID: "a", Kind: "ota", Owner: "DEV-A"})
	_ = store.Save(ctx, interaction.Job{ID: "b", Kind: "ota", Owner: "DEV-B"})

	h := &otaJob{}
	runner, _ := interaction.NewJobRunner(store, h)

	done, pending, err := runner.TryResume(ctx, "DEV-A")
	if err != nil || done != 1 || pending != 0 {
		t.Fatalf("done=%d pending=%d err=%v", done, pending, err)
	}
	if len(h.seen) != 1 || h.seen[0].Owner != "DEV-A" {
		t.Fatalf("只应处理 DEV-A: %+v", h.seen)
	}
	// DEV-B 的任务必须留着。
	jobs, _ := store.Load(ctx)
	if len(jobs) != 1 || jobs[0].ID != "b" {
		t.Fatalf("DEV-B 任务应保留: %+v", jobs)
	}
}

// TestJobResumeKeepsFailedJob 验证失败任务保留，下次扫描再试。
func TestJobResumeKeepsFailedJob(t *testing.T) {
	store := interaction.NewMemoryJobStore()
	ctx := context.Background()
	_ = store.Save(ctx, interaction.Job{ID: "ota-x", Kind: "ota"})

	h := &otaJob{fail: true}
	runner, _ := interaction.NewJobRunner(store, h)

	done, pending, _ := runner.TryResume(ctx, "")
	if done != 0 || pending != 1 {
		t.Fatalf("done=%d pending=%d", done, pending)
	}
	jobs, _ := store.Load(ctx)
	if len(jobs) != 1 {
		t.Fatalf("失败任务应保留，实际 %d", len(jobs))
	}

	// 恢复后第二次扫描完成删除。
	h.fail = false
	done, pending, _ = runner.TryResume(ctx, "")
	if done != 1 || pending != 0 {
		t.Fatalf("第二次 done=%d pending=%d", done, pending)
	}
}
