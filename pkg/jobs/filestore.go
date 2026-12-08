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
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, err
	}
	out := make([]interaction.Job, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if err := ctx.Err(); err != nil {
			return out, err
		}
		raw, rerr := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if rerr != nil {
			continue // 文件被并发删除：跳过
		}
		var j interaction.Job
		if uerr := json.Unmarshal(raw, &j); uerr != nil {
			continue // 损坏文件不阻塞其它任务
		}
		out = append(out, j)
	}
	return out, nil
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
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return fmt.Errorf("[jobs:file] 写临时文件失败: %w", err)
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("[jobs:file] 落盘任务 %s 失败: %w", j.ID, err)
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

// path 把任务 ID 映射成文件名（ID 里可能有 / 等字符）。
func (s *FileStore) path(id string) string {
	safe := strings.NewReplacer("/", "_", "\\", "_", ":", "_", " ", "_").Replace(id)
	return filepath.Join(s.dir, safe+".json")
}
