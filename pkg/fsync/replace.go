package fsync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ReplaceFile reads key from source and replaces the same relative path locally.
// The expected SHA-256 is supplied by the caller. The upload target never changes.
func (s *Syncer) ReplaceFile(source Target, key, digest string) error {
	if !s.include(key) {
		return errors.New("fsync: invalid or excluded replacement key")
	}
	return s.replace(source, func(from *remote) error {
		data, err := from.fetch(key, digest)
		if err != nil {
			return err
		}
		return replaceFile(s.cfg.Dir, key, data)
	})
}

// ReplaceSnapshot installs a complete CompressUpload release into a dedicated
// sync directory. Returns the old directory path if the exchange took place.
// Stop external writers before calling. The caller owns the rollback copy.
func (s *Syncer) ReplaceSnapshot(source Target, id string) (backup string, err error) {
	err = s.replace(source, func(from *remote) error {
		data, err := from.fetch("releases/"+id+".tar.zst", id)
		if err != nil {
			return err
		}
		dir, err := os.MkdirTemp(filepath.Dir(s.cfg.Dir), ".fsync-previous-*")
		if err != nil {
			return err
		}
		if err = unpack(data, dir, from.MaxBytes); err == nil {
			err = exchange(dir, s.cfg.Dir)
		}
		if err != nil {
			os.RemoveAll(dir)
			return err
		}
		backup = dir
		select {
		case s.rewatch <- struct{}{}:
		default:
		}
		return nil
	})
	return backup, err
}

// replace drains any in-flight report before excluding staging. Keep the
// original remote and rebuild the queue from disk even after a failed GET.
func (s *Syncer) replace(source Target, install func(*remote) error) error {
	if s.replica != nil {
		return errors.New("fsync: restore SQLite via Litestream")
	}
	from, err := connect(source)
	if err != nil {
		return err
	}
	from.MaxBytes = min(from.MaxBytes, s.cfg.MaxBytes)
	s.replacing.Add(1)
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	defer s.replacing.Add(-1)
	s.scanMu.Lock()
	defer s.scanMu.Unlock()
	if err = s.clearCache(); err == nil {
		err = install(from)
	}
	scanErr := s.scanLocked(context.Background(), nil)
	if scanErr != nil {
		scanErr = fmt.Errorf("fsync: rescan after replacement: %w", scanErr)
	}
	return errors.Join(err, scanErr)
}

func (s *Syncer) clearCache() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	files, err := os.ReadDir(s.cfg.CacheDir)
	if err != nil {
		return err
	}
	clear(s.index)
	clear(s.pending)
	s.cursor = ""
	for _, f := range files {
		if f.IsDir() || (!strings.HasSuffix(f.Name(), ".json") && !strings.HasPrefix(f.Name(), ".stage-")) {
			continue
		}
		if err = os.Remove(filepath.Join(s.cfg.CacheDir, f.Name())); err != nil {
			return err
		}
	}
	return nil
}

func replaceFile(root, key string, data []byte) error {
	dir := root
	parts := strings.Split(key, "/")
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
			return err
		}
		st, err := os.Lstat(dir)
		if err != nil {
			return err
		}
		if !st.IsDir() {
			return errors.New("fsync: unsafe replacement parent")
		}
	}
	path := filepath.Join(dir, parts[len(parts)-1])
	mode := os.FileMode(0600)
	if st, err := os.Lstat(path); err == nil {
		if !st.Mode().IsRegular() {
			return errors.New("fsync: expected regular file")
		}
		mode = st.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, ".replace-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
