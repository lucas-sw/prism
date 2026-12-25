// Run with go run ./examples/fsync. The default target is a temporary local server.
package main

import (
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
