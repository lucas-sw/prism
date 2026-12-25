package fsync

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

type replica struct{ bin, db, url string }

// NewSQLite delegates WAL capture to Litestream 0.5. Dir must be a
// dedicated local replica directory; Endpoint must identify this database.
// The caller owns the database. Litestream enables WAL on startup.
func NewSQLite(cfg Config, db, bin string) (*Syncer, error) {
	if bin == "" {
		bin = "litestream"
	}
	bin, err := exec.LookPath(bin)
	if err != nil {
		return nil, err
	}
	if cfg.Include != nil {
		return nil, errors.New("fsync: partial SQLite replicas are unsupported")
	}
	db, err = filepath.Abs(db)
	if err != nil {
		return nil, err
	}
	db, err = filepath.EvalSymlinks(db)
	if err != nil {
		return nil, err
	}
	st, err := os.Stat(db)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, errors.New("fsync: expected existing SQLite file")
	}
	if err = os.MkdirAll(cfg.Dir, 0700); err != nil {
		return nil, err
	}
	cfg.Include = func(k string) bool { return strings.HasPrefix(k, "ltx/") && strings.HasSuffix(k, ".ltx") }
	s, err := New(cfg)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(s.cfg.Dir, db)
	if err != nil || filepath.IsLocal(rel) {
		return nil, errors.New("fsync: keep database outside replica directory")
	}
	u := url.URL{Scheme: "file", Path: filepath.ToSlash(s.cfg.Dir)}
	s.replica = &replica{bin, db, u.String()}
	return s, nil
}

func (s *Syncer) watchReplica(parent context.Context) error {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	r := s.replica
	cmd := exec.CommandContext(ctx, r.bin, "replicate", r.db, r.url)
	cmd.Stderr = os.Stderr
	cmd.Cancel = func() error { return cmd.Process.Signal(os.Interrupt) }
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait(); cancel() }()
	err := s.watchFiles(ctx)
	cancel()
	exit := <-done
	if parent.Err() != nil {
		return parent.Err()
	}
	if exit != nil {
		return fmt.Errorf("fsync: litestream: %w", exit)
	}
	if !errors.Is(err, context.Canceled) {
		return err
	}
	return errors.New("fsync: litestream stopped")
}
