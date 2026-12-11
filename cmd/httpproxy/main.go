// Command httpproxy 启动一个边缘文件代理。
//
// 两种上游模式：
//
//	-origin http://127.0.0.1:9000        默认 http 驱动：GET <origin>/<key>
//	-url "https://.../app.bin?...&{key}"  模板驱动：适用于完整预签名地址
//
// 客户端访问：GET http://<host>:<listen>/f/<key>
package main

import (
	"flag"
	"log"
	"net/http"
	"time"

	"github.com/lucas-sw/prism/pkg/httpproxy"
)

func main() {
	listen := flag.String("listen", ":18080", "listen address")
	cache := flag.String("cache", "./edgecache", "cache directory")
	maxSize := flag.Int64("max-size", 20<<30, "cache limit in bytes (0 = unlimited)")
	origin := flag.String("origin", "", "http origin base, e.g. https://bucket.example.com/fw")
	urlTmpl := flag.String("url", "", "full URL template, use {key} as placeholder")
	usbDir := flag.String("usb", "", "local directory (USB mount) to copy files from")
	verbose := flag.Bool("log", true, "enable structured log")
	web := flag.Bool("web", false, "enable built-in /proxy?url= web download proxy")
	webPrivate := flag.Bool("web-private", false, "allow /proxy to reach private addresses (SSRF risk)")
	webUI := flag.Bool("ui", false, "enable /files and /api/files read-only file browser")
	uploadDir := flag.String("upload-dir", "", "enable POST /api/upload, files land in this dir (e.g. USB mount)")
	uploadToken := flag.String("upload-token", "", "token required for uploads (empty disables upload)")
	flag.Parse()

	cfg := httpproxy.Config{CacheDir: *cache, MaxSize: *maxSize, Log: *verbose, WebProxy: *web, AllowPrivateTargets: *webPrivate, WebUI: *webUI, UploadDir: *uploadDir, UploadToken: *uploadToken}
	switch {
	case *usbDir != "":
		cfg.Upstream = httpproxy.Upstream{
			Driver: "file",
			File:   httpproxy.FileOrigin{Root: *usbDir},
		}
	case *urlTmpl != "":
		cfg.Upstream = httpproxy.Upstream{
			Driver: "url",
			URL: httpproxy.URLOrigin{
				Template:   *urlTmpl,
				BaseConfig: httpproxy.BaseConfig{UseSSL: true, Expires: time.Hour},
			},
		}
	case *origin != "":
		cfg.Upstream = httpproxy.Upstream{
			Driver: "http",
			HTTP:   httpproxy.HTTPOrigin{Base: *origin},
		}
	default:
		log.Fatal("need -origin, -url or -usb")
	}

	started := time.Now()
	p, err := httpproxy.New(cfg)
	if err != nil {
		log.Fatal(err)
	}
	defer p.Close()

	mux := http.NewServeMux()
	mux.Handle("/f/", p.Handler())
	mux.Handle("/", p.Handler()) // /files /api/files /api/upload /proxy 等
	mux.Handle("/status", newStatusHandler(func() interface{} { return p.Stats() }, *cache, started))

	hs := &http.Server{
		Addr:              *listen,
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	log.Printf("httpproxy listening on %s", *listen)
	log.Fatal(hs.ListenAndServe())
}
