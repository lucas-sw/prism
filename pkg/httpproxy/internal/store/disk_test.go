package store

import (
	"os"
	"testing"
)

// TestOpenCommitMeta：写入 → 提交 → 读到 bin 与 meta。
func TestOpenCommitMeta(t *testing.T) {
	d, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := d.OpenPart("fw/a.bin")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.File.WriteAt([]byte("hello"), 0); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit("fw/a.bin", 5, `"v1"`); err != nil {
		t.Fatal(err)
	}

	m, ok, err := d.Meta("fw/a.bin")
	if err != nil || !ok || m.Size != 5 || m.ETag != `"v1"` {
		t.Fatalf("meta=%+v ok=%v err=%v", m, ok, err)
	}
	if _, err := os.Stat(d.ObjectPath("fw/a.bin", ".bin")); err != nil {
		t.Fatalf(".bin 不存在: %v", err)
	}
}

// TestSweep：超过上限时按 mtime 删除最旧的。
func TestSweep(t *testing.T) {
	d, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"a", "b", "c"} {
		p, err := d.OpenPart(k)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = p.File.WriteAt([]byte("0123456789"), 0)
		if err := d.Commit(k, 10, ""); err != nil {
			t.Fatal(err)
		}
	}
	freed, err := d.Sweep(15)
	if err != nil {
		t.Fatal(err)
	}
	if freed <= 0 {
		t.Fatalf("应释放部分空间, freed=%d", freed)
	}
}
