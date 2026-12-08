// Package jobs 提供任务持久化的默认实现。
//
// 框架只定义 pkg/interaction 的 JobStore 接口；这里给一个零依赖的文件实现：
// 一条任务一个 JSON 文件，落盘走「同目录 .tmp + rename」，掉电不会留半截文件。
//
// 用法：
//
//	store, err := jobs.NewFileStore("/var/lib/lot/jobs")
//	runner, err := interaction.NewJobRunner(store, otaHandler)
//	rt.SetJobs(runner)   // 启动与登录时框架各扫一次
package jobs

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lucas-sw/prism/pkg/interaction"
)

// FileStore 把每条任务存成一个 JSON 文件。
type FileStore struct {
	dir string
}

// NewFileStore 构造文件存储；目录不存在会自动创建。
func NewFileStore(dir string) (*FileStore, error) {
	if dir == "" {
		return nil, fmt.Errorf("[jobs:file] 需要目录 -> Hint: 传入可写路径")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, fmt.Errorf("[jobs:file] 创建目录 %s 失败: %w", dir, err)
	}
	return &FileStore{dir: dir}, nil
}

// Load 实现 interaction.JobStore。
func (s *FileStore) Load(ctx context.Context) ([]interaction.Job, error) {
	jobs, _, err := s.LoadWithStats(ctx)
	return jobs, err
}

// LoadWithStats 在 Load 的基础上返回被跳过的文件数。
//
// 跳过的含义：读取失败或 JSON 损坏。这类文件不能阻塞其它任务，
// 但完全静默会掩盖磁盘问题，因此单独暴露计数供调用方记日志。
func (s *FileStore) LoadWithStats(ctx context.Context) (jobs []interaction.Job, skipped int, err error) {
	entries, derr := os.ReadDir(s.dir)
	if derr != nil {
		return nil, 0, derr
	}
	jobs = make([]interaction.Job, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if cerr := ctx.Err(); cerr != nil {
			return jobs, skipped, cerr
		}
		raw, rerr := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if rerr != nil {
			skipped++
			continue // 文件被并发删除
		}
		var j interaction.Job
		if uerr := json.Unmarshal(raw, &j); uerr != nil {
			skipped++
			continue // 损坏文件不阻塞其它任务
		}
		jobs = append(jobs, j)
	}
	return jobs, skipped, nil
}

// Save 实现 interaction.JobStore：先写 .tmp 再 rename，保证原子。
func (s *FileStore) Save(_ context.Context, j interaction.Job) error {
	if j.ID == "" {
		return fmt.Errorf("[jobs:file] 任务缺少 ID")
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return fmt.Errorf("[jobs:file] 序列化任务 %s 失败: %w", j.ID, err)
	}
	final := s.path(j.ID)
	tmp := final + ".tmp"
	if err := writeFileSync(tmp, raw); err != nil {
		return fmt.Errorf("[jobs:file] 写临时文件失败: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("[jobs:file] 落盘任务 %s 失败: %w", j.ID, err)
	}
	// rename 是原子的，但目录项本身也要落盘，否则掉电后可能看不到新文件。
	if err := syncDir(s.dir); err != nil {
		return fmt.Errorf("[jobs:file] 同步目录失败: %w", err)
	}
	return nil
}

// Delete 实现 interaction.JobStore。
func (s *FileStore) Delete(_ context.Context, id string) error {
	err := os.Remove(s.path(id))
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// writeFileSync 写文件并 fsync，保证内容是落盘的。
func writeFileSync(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// syncDir 同步目录项（rename 之后调用）。
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// path 把任务 ID 映射成文件名（ID 里可能有 / 等字符）。
func (s *FileStore) path(id string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(id)
	return filepath.Join(s.dir, safe+".json")
}
