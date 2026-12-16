package store

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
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

// TestArchiveLayout 检查未完成的断点、完整包和元数据在不同目录中的生命周期。
func TestArchiveLayout(t *testing.T) {
	dir := t.TempDir()
	d, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const key = "origin-id\x00a/ota/pkg.tar.zst"
	path := filepath.Join(dir, fmt.Sprintf("%x.tar.zst", sha256.Sum256([]byte(key))))
	p, err := d.OpenPart(key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.File.WriteString("pkg"); err != nil {
		t.Fatal(err)
	}
	if err := p.File.Close(); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(key, 8, ""); err == nil {
		t.Fatal("short package was committed")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("incomplete archive is visible: %v", err)
	}
	p, err = d.OpenPart(key)
	if err != nil || p.Size != 3 {
		t.Fatalf("resume offset=%d err=%v", p.Size, err)
	}
	defer p.File.Close()
	if _, err := p.File.WriteAt([]byte("data"), p.Size); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(key, 7, "etag"); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "pkgdata" {
		t.Fatalf("archive=%q err=%v", b, err)
	}
	for _, ext := range []string{".bin", ".part"} {
		if _, err := os.Stat(objectPath(dir, key, ext)); !os.IsNotExist(err) {
			t.Fatalf("unexpected %s: %v", ext, err)
		}
	}
	d, err = New(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := d.Touch(key); err != nil {
		t.Fatal(err)
	}
	if got := d.ObjectPath(key, ".bin"); got != path {
		t.Fatalf("reopened path=%q want=%q", got, path)
	}
	if list, err := d.List(); err != nil || len(list) != 1 || list[0].Key != key || list[0].ETag != "etag" {
		t.Fatalf("reopened list=%v err=%v", list, err)
	}
}

// TestArchiveSweep 检查普通对象和升级包共用限额，清理不触及用户文件。
func TestArchiveSweep(t *testing.T) {
	dir := t.TempDir()
	d, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	const key = "a/pkg.tar.zst"
	for _, k := range []string{key, "b/pkg.tar.zst", "pkg.bin"} {
		p, err := d.OpenPart(k)
		if err != nil {
			t.Fatal(err)
		}
		defer p.File.Close()
		if _, err := p.File.WriteString("data"); err != nil {
			t.Fatal(err)
		}
		if err := d.Commit(k, 4, ""); err != nil {
			t.Fatal(err)
		}
	}
	m, _, err := d.Meta(key)
	if err != nil {
		t.Fatal(err)
	}
	m.ATime = time.Unix(1, 0)
	if err := d.WriteMeta(key, m); err != nil {
		t.Fatal(err)
	}
	const conflict = "external.tar.zst"
	path := d.ObjectPath(conflict, archiveExt)
	if err := os.WriteFile(path, []byte("manual"), 0o644); err != nil {
		t.Fatal(err)
	}
	p, err := d.OpenPart(conflict)
	if err != nil {
		t.Fatal(err)
	}
	defer p.File.Close()
	if _, err := p.File.WriteString("collision"); err != nil {
		t.Fatal(err)
	}
	if err := d.Commit(conflict, 9, ""); err == nil {
		t.Fatal("overwrote an unrelated file")
	}
	if freed, err := d.Sweep(8); err != nil || freed != 4 {
		t.Fatalf("freed=%d err=%v", freed, err)
	}
	for _, ext := range []string{archiveExt, ".meta"} {
		if _, err := os.Stat(d.ObjectPath(key, ext)); !os.IsNotExist(err) {
			t.Fatalf("evicted %s still present: %v", ext, err)
		}
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "manual" {
		t.Fatalf("external file=%q err=%v", got, err)
	}
	if list, err := d.List(); err != nil || len(list) != 2 {
		t.Fatalf("remaining list=%v err=%v", list, err)
	}
	// 替换已缓存的文件后，旧元数据不能导致新文件被重用或清理。
	const replaced = "b/pkg.tar.zst"
	path = d.ObjectPath(replaced, archiveExt)
	if err := os.WriteFile(path, []byte("user"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, time.Unix(1, 0), time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	if d.ObjectPath(replaced, ".bin") == path {
		t.Fatal("unrelated file selected for reuse")
	}
	if freed, err := d.Sweep(1); err != nil || freed != 4 {
		t.Fatalf("freed=%d err=%v", freed, err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "user" {
		t.Fatalf("replaced file=%q err=%v", got, err)
	}
}
