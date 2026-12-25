// Run with go run ./examples/fsync. The default target is a temporary local server.
package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"

	"github.com/lucas-sw/prism/pkg/fsync"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	root, err := os.MkdirTemp("", "prism-fsync-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(root)
	src := filepath.Join(root, "v1")
	if err = os.Mkdir(src, 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(src, "config.json"), []byte(`{"enabled":true}`), 0600); err != nil {
		return err
	}

	var target fsync.Target
	if provider := os.Getenv("FSYNC_PROVIDER"); provider != "" {
		target.Store = &fsync.ObjectStore{
			Provider: provider, Region: os.Getenv("FSYNC_REGION"), Bucket: os.Getenv("FSYNC_BUCKET"),
			Prefix: "prism-example", AccessKey: os.Getenv("FSYNC_AK"), SecretKey: os.Getenv("FSYNC_SK"),
		}
	} else {
		server := localServer()
		defer server.Close()
		target.Endpoint = server.URL
		if err = replaceExample(root, src, server.URL); err != nil {
			return err
		}
	}

	id, err := fsync.CompressUpload(src, target)
	if err != nil {
		return err
	}
	fmt.Println("Uploaded releases/" + id + ".tar.zst")
	dest := filepath.Join(root, "restored")
	if err = fsync.DownloadExtract(target, id, dest); err != nil {
		return err
	}
	restored, err := os.ReadFile(filepath.Join(dest, "config.json"))
	if err != nil {
		return err
	}
	fmt.Println("Restored", string(restored))
	return nil
}

func localServer() *httptest.Server {
	var objects sync.Map
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPut:
			data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 8<<20))
			if err != nil {
				w.WriteHeader(400)
				return
			}
			objects.Store(r.URL.Path, data)
			w.WriteHeader(201)
		case http.MethodGet:
			data, ok := objects.Load(r.URL.Path)
			if !ok {
				http.NotFound(w, r)
				return
			}
			w.Write(data.([]byte))
		default:
			w.WriteHeader(405)
		}
	}))
}

// replaceExample simulates an S1 upload and an S2 restore command.
// A running Syncer handles Scan and Report on its own.
func replaceExample(root, src, endpoint string) error {
	ctx := context.Background()
	source := fsync.Target{Endpoint: endpoint + "/S1"}
	cache := filepath.Join(root, "cache")
	s1, err := fsync.New(fsync.Config{Dir: src, CacheDir: cache, Target: source})
	if err != nil {
		return err
	}
	if err = s1.Scan(ctx); err != nil {
		return err
	}
	if err = s1.Report(ctx); err != nil {
		return err
	}
	const key = "config.json"
	original, err := os.ReadFile(filepath.Join(src, key))
	if err != nil {
		return err
	}
	// In production the control plane supplies this trusted digest.
	digest := fmt.Sprintf("%x", sha256.Sum256(original))
	dir := filepath.Join(root, "S2")
	if err = os.Mkdir(dir, 0700); err != nil {
		return err
	}
	if err = os.WriteFile(filepath.Join(dir, key), []byte(`{"enabled":false}`), 0600); err != nil {
		return err
	}
	s2, err := fsync.New(fsync.Config{Dir: dir, CacheDir: cache, Target: fsync.Target{Endpoint: endpoint + "/S2"}, BatchSize: 1})
	if err != nil {
		return err
	}
	if err = s2.Scan(ctx); err != nil {
		return err
	}
	if err = s2.ReplaceFile(source, key, digest); err != nil {
		return err
	}
	if err = s2.Report(ctx); err != nil {
		return err
	}
	fmt.Println("Replaced S2/config.json from S1 and uploaded to S2")
	return nil
}
