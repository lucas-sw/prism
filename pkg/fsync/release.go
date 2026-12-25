package fsync

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"

	"github.com/klauspost/compress/zstd"
)

const maxFiles = 4096

// CompressUpload packages all regular files in a stable, trusted directory.
// It returns the SHA-256 of the uploaded tar.zst. No cache or watcher is used.
func CompressUpload(dir string, target Target) (string, error) {
	s, err := connect(target)
	if err != nil {
		return "", err
	}
	dir, err = directory(dir)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	enc, err := zstd.NewWriter(&buf, zstd.WithEncoderConcurrency(1), zstd.WithEncoderLevel(zstd.SpeedFastest), zstd.WithWindowSize(1<<20))
	if err != nil {
		return "", err
	}
	tw := tar.NewWriter(enc)
	remaining := s.MaxBytes
	count := 0
	err = filepath.WalkDir(dir, func(name string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if !d.Type().IsRegular() {
			return errors.New("fsync: expected regular files")
		}
		key, err := filepath.Rel(dir, name)
		if err != nil {
			return err
		}
		key = filepath.ToSlash(key)
		if !safe(key) {
			return errors.New("fsync: invalid archive path")
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		count++
		remaining -= info.Size()
		if remaining < 0 || count > maxFiles {
			return errors.New("fsync: snapshot exceeds limit")
		}
		f, err := os.Open(name)
		if err != nil {
			return err
		}
		defer f.Close()
		h := &tar.Header{Name: key, Size: info.Size(), Mode: int64(info.Mode().Perm() & 0700), Typeflag: tar.TypeReg}
		if err = tw.WriteHeader(h); err != nil {
			return err
		}
		if _, err = io.CopyN(tw, f, info.Size()); err != nil {
			return err
		}
		after, err := f.Stat()
		if err != nil {
			return err
		}
		if !os.SameFile(info, after) || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
			return errors.New("fsync: source changed during publish")
		}
		return nil
	})
	if err != nil {
		enc.Close()
		return "", err
	}
	if count == 0 {
		enc.Close()
		return "", errors.New("fsync: empty snapshot")
	}
	if err = tw.Close(); err != nil {
		enc.Close()
		return "", err
	}
	if err = enc.Close(); err != nil {
		return "", err
	}
	if int64(buf.Len()) > s.MaxBytes {
		return "", errors.New("fsync: compressed snapshot exceeds limit")
	}
	id := hash(buf.Bytes())
	if err = s.put(context.Background(), "releases/"+id+".tar.zst", buf.Bytes(), id); err != nil {
		return "", err
	}
	return id, nil
}

func (s *remote) fetch(key, digest string) ([]byte, error) {
	if !safe(key) || len(digest) != 64 {
		return nil, errors.New("fsync: require a local key and SHA-256")
	}
	if _, err := hex.DecodeString(digest); err != nil {
		return nil, err
	}
	req, err := http.NewRequest(http.MethodGet, s.Endpoint+"/"+escapeKey(key), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept-Encoding", "identity")
	if s.Token != "" {
		req.Header.Set("Authorization", "Bearer "+s.Token)
	}
	if s.Store != nil {
		if err = s.Store.sign(req, hash(nil)); err != nil {
			return nil, err
		}
	}
	resp, err := s.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("fsync: GET HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, s.MaxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > s.MaxBytes || hash(data) != digest {
		return nil, errors.New("fsync: oversized or corrupt download")
	}
	return data, nil
}

// DownloadExtract verifies a trusted ID and extracts to a new directory.
// The caller serializes changes to dest and manages version activation.
func DownloadExtract(target Target, id, dest string) error {
	s, err := connect(target)
	if err != nil {
		return err
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		return errors.New("fsync: expected an unused destination")
	}
	data, err := s.fetch("releases/"+id+".tar.zst", id)
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp(filepath.Dir(dest), ".restore-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if err = unpack(data, dir, s.MaxBytes); err != nil {
		return err
	}

	return os.Rename(dir, dest)
}

func unpack(data []byte, dir string, limit int64) error {
	dec, err := zstd.NewReader(bytes.NewReader(data), zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxWindow(1<<20), zstd.WithDecoderLowmem(true))
	if err != nil {
		return err
	}
	defer dec.Close()
	// Bound tar metadata and padding as well as the extracted payload.
	input := &io.LimitedReader{R: dec, N: limit + maxFiles*4096}
	tr := tar.NewReader(input)
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			if n == 0 {
				return errors.New("fsync: empty archive")
			}
			if extra, e := io.Copy(io.Discard, input); e != nil || extra != 0 || input.N == 0 {
				return errors.New("fsync: invalid zstd trailer")
			}
			return nil
		}
		if err != nil {
			return err
		}
		if h.Typeflag != tar.TypeReg || !safe(h.Name) || n >= maxFiles || h.Size > limit {
			return errors.New("fsync: invalid archive entry")
		}
		limit -= h.Size
		name := filepath.Join(dir, filepath.FromSlash(h.Name))
		if err = os.MkdirAll(filepath.Dir(name), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600|os.FileMode(h.Mode)&0100)
		if err != nil {
			return err
		}
		_, err = io.CopyN(f, tr, h.Size)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return err
		}
	}
}
