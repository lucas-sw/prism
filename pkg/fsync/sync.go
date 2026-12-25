// Package fsync watches a local directory and periodically PUTs changed files.
// It keeps the latest observed version per path, not a history of every write.
package fsync

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// Target defines the HTTP endpoint or object store and transfer limits.
type Target struct {
	Endpoint string
	Token    string       // HTTPS only
	Store    *ObjectStore // alternative to Endpoint and Token
	Client   *http.Client
	MaxBytes int64 // defaults to 8 MiB
}

type remote struct {
	Target
	client http.Client
}

type Config struct {
	Target
	Dir, CacheDir string
	Interval      time.Duration                  // defaults to 1 minute
	BatchSize     int                            // attempts per Report, zero drains the pending snapshot
	Include       func(relativePath string) bool // nil skips common SQLite and temporary files
	OnError       func(error)                    // Run reports recoverable errors here
}

// A nil payload denotes an acknowledged version. A non-nil empty slice
// represents a pending zero-byte file.
type entry struct {
	Path string
	Hash string
	Data *[]byte
}

type Syncer struct {
	replacing atomic.Int32 // queued or running replacements
	rewatch   chan struct{}
	cursor    string // last attempted path, protected by reportMu
	replica   *replica
	cfg       Config
	*remote
	scanMu, reportMu, mu sync.Mutex
	index                map[string]string
	pending              map[string]bool
}

func hash(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func directory(dir string) (string, error) {
	if dir == "" {
		return "", errors.New("fsync: missing directory")
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	st, err := os.Stat(real)
	if err != nil {
		return "", err
	}
	if !st.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return real, nil
}

func connect(cfg Target) (*remote, error) {
	if cfg.Store != nil {
		if cfg.Endpoint != "" || cfg.Token != "" {
			return nil, errors.New("fsync: use either Store or HTTP settings")
		}
		store := *cfg.Store
		endpoint, err := store.endpoint()
		if err != nil {
			return nil, err
		}
		cfg.Store = &store
		cfg.Endpoint = endpoint
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "http" && u.Scheme != "https") || strings.ContainsAny(cfg.Endpoint, "?#") {
		return nil, errors.New("fsync: expected HTTP(S) base URL without credentials, query or fragment")
	}
	if cfg.Token != "" && u.Scheme != "https" {
		return nil, errors.New("fsync: token requires HTTPS")
	}
	cfg.Endpoint = strings.TrimRight(cfg.Endpoint, "/")
	if cfg.MaxBytes == 0 {
		cfg.MaxBytes = 8 << 20
	}
	if cfg.MaxBytes < 0 || cfg.MaxBytes > 1<<30 {
		return nil, errors.New("fsync: invalid file limit")
	}
	s := &remote{Target: cfg}
	if cfg.Client != nil {
		s.client = *cfg.Client
	}
	if s.client.Timeout == 0 {
		s.client.Timeout = 30 * time.Second
	}
	s.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return s, nil
}

// New opens a private cache. Use one writer per (Dir, CacheDir, Endpoint).
func New(cfg Config) (*Syncer, error) {
	if cfg.BatchSize < 0 {
		return nil, errors.New("fsync: negative batch size")
	}
	if cfg.Interval == 0 {
		cfg.Interval = time.Minute
	}
	if cfg.Interval < 0 {
		return nil, errors.New("fsync: negative interval")
	}
	r, err := connect(cfg.Target)
	if err != nil {
		return nil, err
	}
	cfg.Target = r.Target
	cfg.Dir, err = directory(cfg.Dir)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(cfg.CacheDir, 0700); err != nil {
		return nil, err
	}
	cfg.CacheDir, err = directory(cfg.CacheDir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(cfg.Dir, cfg.CacheDir)
	if err != nil || filepath.IsLocal(rel) {
		return nil, errors.New("fsync: keep cache outside source directory")
	}
	cfg.CacheDir = filepath.Join(cfg.CacheDir, hash([]byte(cfg.Dir+"\x00"+cfg.Endpoint)))
	if err = os.MkdirAll(cfg.CacheDir, 0700); err != nil {
		return nil, err
	}
	s := &Syncer{rewatch: make(chan struct{}, 1), remote: r, cfg: cfg, index: map[string]string{}, pending: map[string]bool{}}
	files, err := os.ReadDir(cfg.CacheDir)
	if err != nil {
		return nil, err
	}
	for _, f := range files {
		if !strings.HasSuffix(f.Name(), ".json") {
			continue
		}
		name := filepath.Join(cfg.CacheDir, f.Name())
		e, err := readEntry(name)
		if err != nil {
			return nil, err
		}
		if !safe(e.Path) || s.filename(e.Path) != name || e.Data != nil && hash(*e.Data) != e.Hash {
			return nil, fmt.Errorf("fsync: invalid cache %s", name)
		}
		s.index[e.Path] = e.Hash
		if e.Data != nil && s.include(e.Path) {
			s.pending[e.Path] = true
		}
	}
	return s, nil
}

func safe(k string) bool {
	if !utf8.ValidString(k) || strings.Contains(k, "\\") {
		return false
	}
	for _, p := range strings.Split(k, "/") {
		if p == "" || p == "." || p == ".." {
			return false
		}
	}
	return filepath.IsLocal(filepath.FromSlash(k))
}

func (s *Syncer) filename(k string) string {
	return filepath.Join(s.cfg.CacheDir, hash([]byte(k))+".json")
}

func readEntry(name string) (entry, error) {
	var e entry
	b, err := os.ReadFile(name)
	if err == nil {
		err = json.Unmarshal(b, &e)
	}
	return e, err
}

// save is called under mu. Publish the new index only after the rename.
func (s *Syncer) save(e entry) error {
	f, err := os.CreateTemp(s.cfg.CacheDir, ".stage-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(e)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), s.filename(e.Path)); err != nil {
		return err
	}
	s.index[e.Path] = e.Hash
	if e.Data != nil {
		s.pending[e.Path] = true
	} else {
		delete(s.pending, e.Path)
	}
	return nil
}

func (s *Syncer) include(k string) bool {
	if !safe(k) {
		return false
	}
	if s.cfg.Include != nil {
		return s.cfg.Include(k)
	}
	for _, suffix := range []string{".db", ".sqlite", ".sqlite3", "-wal", "-shm", "-journal", ".tmp"} {
		if strings.HasSuffix(strings.ToLower(k), suffix) {
			return false
		}
	}
	return true
}

func (s *Syncer) stage(name, k string) error {
	fi, err := os.Lstat(name)
	if err != nil {
		return err
	}
	if fi.Size() > s.cfg.MaxBytes {
		return fmt.Errorf("fsync: %s exceeds file limit", k)
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, s.cfg.MaxBytes+1))
	if err != nil {
		return err
	}
	if int64(len(b)) > s.cfg.MaxBytes {
		return fmt.Errorf("fsync: %s exceeds file limit", k)
	}
	after, err := f.Stat()
	if err != nil {
		return err
	}
	if !os.SameFile(fi, after) || fi.Size() != int64(len(b)) || fi.Size() != after.Size() || !fi.ModTime().Equal(after.ModTime()) {
		return fmt.Errorf("fsync: %s changed during scan", k)
	}
	digest := hash(b)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index[k] == digest {
		return nil
	}
	return s.save(entry{k, digest, &b})
}

// Scan caches a full local reconciliation without contacting the server.
func (s *Syncer) Scan(ctx context.Context) error { return s.scan(ctx, nil) }

func (s *Syncer) scan(ctx context.Context, watch func(string) error) error {
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	return s.scanLocked(ctx, watch)
}

func (s *Syncer) scanLocked(ctx context.Context, watch func(string) error) error {
	var errs []error
	err := filepath.WalkDir(s.cfg.Dir, func(name string, d os.DirEntry, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			errs = append(errs, err)
			return nil
		}
		if d.IsDir() {
			if watch != nil {
				if err := watch(name); err != nil {
					errs = append(errs, err)
				}
			}
			return nil
		}
		k, err := filepath.Rel(s.cfg.Dir, name)
		if err != nil {
			return err
		}
		k = filepath.ToSlash(k)
		if d.Type().IsRegular() && s.include(k) {
			if err := s.stage(name, k); err != nil {
				errs = append(errs, err)
			}
		}
		return nil
	})
	return errors.Join(append(errs, err)...)
}

// Pending returns a point-in-time list of unacknowledged files.
func (s *Syncer) Pending() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var keys []string
	for k := range s.pending {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
