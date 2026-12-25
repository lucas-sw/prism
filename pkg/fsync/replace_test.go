package fsync

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestReplaceFileBatch(t *testing.T) {
	ctx := context.Background()
	dir, cache := t.TempDir(), t.TempDir()
	const key = "net/参数 +.json"
	write(t, dir+"/"+key, "S2")
	write(t, dir+"/other", "keep")
	write(t, dir+"/stale", "never send")
	var s *Syncer
	var puts []string
	var mu sync.Mutex
	fetching := make(chan struct{})
	resume := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			if r.URL.Path != "/S1/"+key {
				t.Error(r.URL.Path)
			}
			close(fetching)
			<-resume
			io.WriteString(w, "S1")
		case "PUT":
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			puts = append(puts, r.URL.Path+"="+string(b))
			mu.Unlock()
		default:
			t.Error(r.Method)
		}
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(resume) })
	defer unblock()
	cfg := Config{Dir: dir, CacheDir: cache, Target: Target{Endpoint: srv.URL + "/S2"}, BatchSize: 1}
	s, err := New(cfg)
	check(t, err)
	check(t, s.Scan(ctx))
	check(t, os.Remove(dir+"/stale"))
	sibling := cfg
	sibling.Target.Endpoint = srv.URL + "/S3"
	other, err := New(sibling)
	check(t, err)
	check(t, other.Scan(ctx))
	done := make(chan error, 1)
	go func() { done <- s.ReplaceFile(Target{Endpoint: srv.URL + "/S1"}, key, hash([]byte("S1"))) }()
	select {
	case <-fetching:
	case err := <-done:
		t.Fatalf("GET failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("no GET")
	}
	if len(s.Pending()) != 0 {
		t.Fatal("stale pending files")
	}
	entries, err := os.ReadDir(s.cfg.CacheDir)
	check(t, err)
	if len(entries) != 0 {
		t.Fatal("disk cache not cleared")
	}
	if s.reportMu.TryLock() {
		s.reportMu.Unlock()
		t.Fatal("report not paused")
	}
	if s.scanMu.TryLock() {
		s.scanMu.Unlock()
		t.Fatal("scan not paused")
	}
	report := make(chan error, 1)
	go func() { report <- s.Report(ctx) }()
	unblock()
	check(t, <-done)
	check(t, <-report)
	if len(s.Pending()) != 1 {
		t.Fatal(s.Pending())
	}
	check(t, s.Report(ctx))
	mu.Lock()
	got := strings.Join(puts, ",")
	mu.Unlock()
	if got != "/S2/"+key+"=S1,/S2/other=keep" {
		t.Fatal(got)
	}
	restarted, err := New(cfg)
	check(t, err)
	if len(restarted.Pending()) != 0 {
		t.Fatal("stale cache after restart")
	}
	other, err = New(sibling)
	check(t, err)
	if len(other.Pending()) != 2 {
		t.Fatal("other task cache cleared")
	}
}

func TestReplaceFailure(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/config", "old")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/missing" {
			w.WriteHeader(404)
			return
		}
		io.WriteString(w, "bad")
	}))
	defer srv.Close()
	target := Target{Endpoint: srv.URL}
	s, err := New(Config{Dir: dir, CacheDir: t.TempDir(), Target: target})
	check(t, err)
	outside := t.TempDir()
	check(t, os.Symlink(outside, dir+"/link"))
	for _, k := range []string{"../escape", "config", "missing", "live.db", "link/x"} {
		digest := hash([]byte("bad"))
		if k == "config" {
			digest = hash([]byte("good"))
		}
		if s.ReplaceFile(target, k, digest) == nil {
			t.Fatal(k)
		}
	}
	if _, err := os.Stat(outside + "/x"); !os.IsNotExist(err) {
		t.Fatal("escaped root")
	}
	data, err := os.ReadFile(dir + "/config")
	check(t, err)
	if string(data) != "old" || strings.Join(s.Pending(), ",") != "config" {
		t.Fatal("lost original configuration")
	}
}

func TestReplaceSnapshotRunning(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("requires directory exchange")
	}
	var objects sync.Map
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "PUT" {
			b, _ := io.ReadAll(r.Body)
			objects.Store(r.URL.Path, string(b))
			return
		}
		if b, ok := objects.Load(r.URL.Path); ok {
			io.WriteString(w, b.(string))
			return
		}
		w.WriteHeader(404)
	}))
	defer srv.Close()
	s1 := Target{Endpoint: srv.URL + "/S1"}
	source, dir := t.TempDir(), t.TempDir()
	write(t, source+"/config", "restored")
	write(t, dir+"/old", "previous")
	id, err := CompressUpload(source, s1)
	check(t, err)
	s, err := New(Config{Dir: dir, CacheDir: t.TempDir(), Target: Target{Endpoint: srv.URL + "/S2"}, Interval: 50 * time.Millisecond})
	check(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(ctx) }()
	defer func() { cancel(); <-done }()
	uploaded := func(key, value string) func() bool {
		return func() bool { v, _ := objects.Load("/S2/" + key); return v == value }
	}
	wait(t, uploaded("old", "previous"))
	backup, err := s.ReplaceSnapshot(s1, id)
	check(t, err)
	b, err := os.ReadFile(filepath.Join(backup, "old"))
	check(t, err)
	if string(b) != "previous" {
		t.Fatal("bad backup")
	}
	if _, err = os.Stat(dir + "/old"); !os.IsNotExist(err) {
		t.Fatal("mixed releases")
	}
	wait(t, uploaded("config", "restored"))
	write(t, dir+"/config", "modified")
	wait(t, uploaded("config", "modified"))
}

func BenchmarkBatch(b *testing.B) {
	dir := b.TempDir()
	for i := 0; i < 16; i++ {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprint(i)), []byte("cfg"), 0600); err != nil {
			b.Fatal(err)
		}
	}
	target := Target{Endpoint: "https://example.org", Client: &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		r.Body.Close()
		return &http.Response{StatusCode: 200, Body: http.NoBody}, nil
	})}}
	s, err := New(Config{Dir: dir, CacheDir: b.TempDir(), Target: target, BatchSize: 16})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		b.StopTimer()
		clear(s.index)
		if err = s.Scan(context.Background()); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		if err = s.Report(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}

func TestReplaceInterruptsBatch(t *testing.T) {
	dir := t.TempDir()
	write(t, dir+"/a", "first")
	write(t, dir+"/b", "stale")
	started, release := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/S2/a":
			close(started)
			<-release
		case "/S1/b":
			io.WriteString(w, "new")
		default:
			t.Errorf("unexpected transfer %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()
	s, err := New(Config{Dir: dir, CacheDir: t.TempDir(), Target: Target{Endpoint: srv.URL + "/S2"}, BatchSize: 2})
	check(t, err)
	ctx := context.Background()
	check(t, s.Scan(ctx))
	done := make(chan error, 2)
	go func() { done <- s.Report(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first PUT never started")
	}
	go func() { done <- s.ReplaceFile(Target{Endpoint: srv.URL + "/S1"}, "b", hash([]byte("new"))) }()
	wait(t, func() bool { return s.replacing.Load() > 0 })
	unblock()
	check(t, <-done)
	check(t, <-done)
	b, err := os.ReadFile(dir + "/b")
	check(t, err)
	if string(b) != "new" {
		t.Fatal(string(b))
	}
}
