package fsync

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
)

// Report sends pending snapshots once. Schedule it externally when using Watch.
func (s *Syncer) Report(ctx context.Context) error {
	s.reportMu.Lock()
	defer s.reportMu.Unlock()
	var errs []error
	keys := s.Pending()
	limit := len(keys)
	start := 0
	if n := s.cfg.BatchSize; n > 0 {
		limit = min(limit, n)
		// Rotate past failures so one broken path cannot starve the rest.
		start = sort.Search(len(keys), func(i int) bool { return keys[i] > s.cursor })
	}
	for i := 0; i < limit; i++ {
		// Finish only the in-flight PUT when a restore is requested.
		if s.replacing.Load() > 0 {
			break
		}
		k := keys[(start+i)%len(keys)]
		if err := ctx.Err(); err != nil {
			return errors.Join(append(errs, err)...)
		}
		if !s.include(k) {
			continue
		}
		s.cursor = k
		if err := s.send(ctx, k); err != nil {
			errs = append(errs, fmt.Errorf("fsync %s: %w", k, err))
		}
	}
	return errors.Join(errs...)
}

func (s *Syncer) send(ctx context.Context, k string) error {
	e, err := readEntry(s.filename(k))
	if err != nil {
		return err
	}
	if e.Path != k || e.Data == nil || hash(*e.Data) != e.Hash {
		return errors.New("invalid pending file")
	}
	if err := s.put(ctx, k, *e.Data, e.Hash); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.index[k] != e.Hash {
		return nil
	} // newer version staged during upload
	e.Data = nil
	return s.save(e)
}

func (s *remote) put(ctx context.Context, k string, data []byte, digest string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, s.Endpoint+"/"+escapeKey(k), bytes.NewReader(data))
	if err != nil {
		return err
	}
	if s.Store == nil {
		req.Header.Set("X-Content-SHA256", digest)
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	if s.Store != nil {
		if err := s.Store.sign(req, digest); err != nil {
			return err
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	switch resp.StatusCode {
	case 200, 201, 204:
	default:
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return nil
}
