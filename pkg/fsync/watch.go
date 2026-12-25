package fsync

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"time"

	"github.com/fsnotify/fsnotify"
)

func (s *Syncer) notify(err error) {
	if err == nil || errors.Is(err, context.Canceled) {
		return
	}
	if s.cfg.OnError == nil {
		log.Printf("[fsync] %v", err)
		return
	} else {
		s.cfg.OnError(err)
	}
}

// Watch subscribes recursively and only writes to the local queue.
// Reconcile periodically even if the OS drops events or a directory is replaced.
func (s *Syncer) Watch(ctx context.Context) error {
	if s.replica != nil {
		return s.watchReplica(ctx)
	}
	return s.watchFiles(ctx)
}

func (s *Syncer) watchFiles(ctx context.Context) error {
	for {
		if err := s.watchOnce(ctx); err != nil {
			return err
		}
	}
}

// A directory exchange leaves OS watches attached to the previous directory.
func (s *Syncer) watchOnce(ctx context.Context) error {
	w, err := fsnotify.NewWatcher()
	if err != nil {
		return err
	}
	defer w.Close()
	scan := func() {
		watched := make(map[string]bool)
		for _, name := range w.WatchList() {
			watched[name] = true
		}
		s.notify(s.scan(ctx, func(name string) error {
			if watched[name] {
				return nil
			}
			return w.Add(name)
		}))
	}
	scan()
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	var batch <-chan time.Time
	dirty := map[string]struct{}{}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-s.rewatch:
			return nil
		case event, ok := <-w.Events:
			if !ok {
				return errors.New("fsync: watcher closed")
			}
			dirty[event.Name] = struct{}{}
			if batch == nil {
				batch = time.After(200 * time.Millisecond)
			}
		case e, ok := <-w.Errors:
			if !ok {
				return errors.New("fsync: watcher closed")
			}
			s.notify(e)
			scan()
		case <-batch:
			batch = nil
			if s.stageChanges(ctx, dirty) {
				scan()
			}
			clear(dirty)
		case <-tick.C:
			scan()
		}
	}
}

// Run starts the local source and one periodic reporter. Cancel ctx to stop.
func (s *Syncer) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(s.cfg.Interval)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				s.notify(s.Report(ctx))
			}
		}
	}()
	err := s.Watch(ctx)
	cancel()
	<-done
	return err
}

// stageChanges requests a full scan only for directory topology changes.
func (s *Syncer) stageChanges(ctx context.Context, dirty map[string]struct{}) bool {
	for name := range dirty {
		if ctx.Err() != nil {
			return false
		}
		info, err := os.Lstat(name)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			s.notify(err)
			continue
		}
		if info.IsDir() {
			return true
		}
		rel, err := filepath.Rel(s.cfg.Dir, name)
		if err != nil {
			s.notify(err)
			continue
		}
		k := filepath.ToSlash(rel)
		if !info.Mode().IsRegular() || !s.include(k) {
			continue
		}
		parent, err := filepath.EvalSymlinks(filepath.Dir(name))
		if err != nil || parent != filepath.Dir(name) {
			continue
		}
		s.scanMu.Lock()
		err = s.stage(name, k)
		s.scanMu.Unlock()
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			s.notify(err)
		}
	}
	return false
}
