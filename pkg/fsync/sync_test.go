package fsync

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func write(t *testing.T, name, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func check(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func wait(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timeout")
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func TestQueue(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "nest", "文 件#.json")
	var count atomic.Int32
	var s *Syncer
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, e := io.ReadAll(r.Body)
		if e != nil || r.Method != "PUT" || r.URL.Path != "/base/nest/文 件#.json" || r.Header.Get("X-Content-SHA256") != hash(b) || r.Header.Get("Authorization") != "Bearer test" {
			t.Error("bad request")
		}
		switch count.Add(1) {
		case 1:
			w.WriteHeader(503)
			return
		case 2:
			if string(b) != "latest" {
				t.Error("lost cached file")
			}
			if err := os.WriteFile(path, []byte("newer"), 0600); err != nil {
				t.Error(err)
			}
			if err := s.Scan(ctx); err != nil {
				t.Error(err)
			}
		case 3:
			if string(b) != "newer" {
				t.Error("old ack overwrote change")
			}
		default:
			t.Error("unexpected upload")
		}
		w.WriteHeader(204)
	}))
	defer srv.Close()
	cfg := Config{Dir: dir, CacheDir: t.TempDir(), Target: Target{Endpoint: srv.URL + "/base", Client: srv.Client(), Token: "test"}}
	var err error
	s, err = New(cfg)
	check(t, err)
	write(t, path, "old")
	write(t, dir+"/live.db", "ignore")
	write(t, dir+"/x.tmp", "ignore")
	check(t, os.Symlink(path, dir+"/link"))
	check(t, s.Scan(ctx))
	write(t, path, "latest")
	check(t, s.Scan(ctx))
	if count.Load() != 0 || len(s.Pending()) != 1 {
		t.Fatal(s.Pending())
	}
	if s.Report(ctx) == nil {
		t.Fatal("lost failure")
	}
	check(t, os.Remove(path))
	s, err = New(cfg)
	check(t, err)
	check(t, s.Report(ctx))
	if len(s.Pending()) != 1 {
		t.Fatal("lost race")
	}
	check(t, s.Report(ctx))
	s, err = New(cfg)
	check(t, err)
	check(t, s.Scan(ctx))
	check(t, s.Report(ctx))
	if count.Load() != 3 || len(s.Pending()) != 0 {
		t.Fatal(count.Load())
	}
}

func TestWatchAndTimer(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { count.Add(1) }))
	defer srv.Close()
	dir := t.TempDir()
	write(t, dir+"/first", "")
	s, err := New(Config{Dir: dir, CacheDir: t.TempDir(), Target: Target{Endpoint: srv.URL}, Interval: 100 * time.Millisecond})
	check(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	wait(t, func() bool { return count.Load() == 1 })
	write(t, dir+"/new/sub/a", "second")
	wait(t, func() bool { return count.Load() == 2 && len(s.Pending()) == 0 })
	cancel()
	if !errors.Is(<-done, context.Canceled) {
		t.Fatal("stop")
	}
}

func TestSQLiteRestore(t *testing.T) {
	bin := os.Getenv("LITESTREAM_BIN")
	if bin == "" {
		t.Skip("set LITESTREAM_BIN for integration")
	}
	root := t.TempDir()
	sql := func(db, q string) string {
		out, e := exec.Command("sqlite3", "-cmd", ".timeout 5000", db, q).CombinedOutput()
		if e != nil {
			t.Fatalf("%s: %v", out, e)
		}
		return strings.TrimSpace(string(out))
	}
	db := root + "/source.db"
	sql(db, "CREATE TABLE items(n INTEGER); INSERT INTO items VALUES(1)")
	dest := root + "/remote"
	var uploads atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, e := io.ReadAll(r.Body)
		if e != nil || hash(b) != r.Header.Get("X-Content-SHA256") || !strings.HasSuffix(r.URL.Path, ".ltx") {
			t.Error("bad LTX")
			w.WriteHeader(400)
			return
		}
		p := dest + r.URL.Path
		if e = os.MkdirAll(filepath.Dir(p), 0700); e == nil {
			e = os.WriteFile(p, b, 0600)
		}
		if e != nil {
			t.Error(e)
			w.WriteHeader(500)
			return
		}
		uploads.Add(1)
	}))
	defer server.Close()
	s, e := NewSQLite(Config{Dir: root + "/replica", CacheDir: root + "/cache", Target: Target{Endpoint: server.URL}, Interval: 100 * time.Millisecond, OnError: func(e error) { t.Log(e) }}, db, bin)
	check(t, e)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() {
		cancel()
		if e := <-done; !errors.Is(e, context.Canceled) {
			t.Error(e)
		}
	}()
	wait(t, func() bool { return uploads.Load() > 0 && len(s.Pending()) == 0 })
	old := uploads.Load()
	sql(db, "INSERT INTO items VALUES(2)")
	wait(t, func() bool { return uploads.Load() > old && len(s.Pending()) == 0 })
	restored := root + "/restored.db"
	out, e := exec.Command(bin, "restore", "-o", restored, "file://"+dest).CombinedOutput()
	if e != nil {
		t.Fatalf("restore %v %s", e, out)
	}
	if got := sql(restored, "select sum(n) from items"); got != "3" {
		t.Fatal(got)
	}
}
