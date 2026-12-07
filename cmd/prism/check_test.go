package main

import "testing"

// TestCheckIsolation 覆盖 5 条单向 DAG 规则的正反例。
func TestCheckIsolation(t *testing.T) {
	base := map[string]string{
		"go.mod":                                        "module example.com/demo\n\ngo 1.21\n",
		"apps/ceis/internal/app.go":                     "package ceis\n",
		"apps/ogcp/internal/app.go":                     "package ogcp\n",
		"internal/pb/ceis/ceis.proto":                   "x",
		"internal/pb/ogcp/ogcp.proto":                   "x",
		"apps/ceis/api/api.go":                          "package api\n",
		"internal/common/consts.go":                     "package common\n",
		"apps/ceis/internal/gen/p/prism.go":             "package p\n",
		"apps/ceis/internal/bootstrap/run.go":           "package bootstrap\n",
		"apps/ceis/internal/service/session/service.go": "package session\n",
	}
	cases := []struct {
		name string
		file string
		src  string
		want int
	}{
		{"common import apps 拦截", "internal/common/x.go", "package common\n\nimport _ \"example.com/demo/apps/ceis\"\n", 1},
		{"common import gen 拦截", "internal/common/y.go", "package common\n\nimport _ \"example.com/demo/internal/gen/p\"\n", 1},
		{"common 纯标准库允许", "internal/common/z.go", "package common\n\nimport \"strings\"\n\nvar _ = strings.TrimSpace\n", 0},

		{"proto import 自身业务拦截", "apps/ceis/proto/p.go", "package ceis\n\nimport _ \"example.com/demo/apps/ceis\"\n", 1},
		{"proto import common 拦截", "apps/ceis/proto/q.go", "package ceis\n\nimport _ \"example.com/demo/internal/common\"\n", 1},
		{"proto import prism runtime 允许", "apps/ceis/proto/r.go", "package ceis\n\nimport _ \"github.com/lucas-sw/prism/pkg/interaction\"\n", 0},
		{"proto import 其他协议包允许（派生角色胶水）", "apps/ceis/proto/derived.go", "package ceis\n\nimport _ \"example.com/demo/internal/pb/ogcp\"\n", 0},

		{"api import gen 拦截", "apps/ceis/api/a.go", "package api\n\nimport _ \"example.com/demo/internal/gen/p\"\n", 1},
		{"api import 业务包拦截", "apps/ceis/api/b.go", "package api\n\nimport _ \"example.com/demo/apps/ogcp\"\n", 1},
		{"api import 他服 proto 允许", "apps/ceis/api/c.go", "package api\n\nimport _ \"example.com/demo/internal/pb/ogcp\"\n", 0},
		{"api import common 允许", "apps/ceis/api/d.go", "package api\n\nimport _ \"example.com/demo/internal/common\"\n", 0},

		{"业务 import 他 app 实现 拦截", "apps/ceis/internal/app2.go", "package ceis\n\nimport _ \"example.com/demo/apps/ogcp/internal/gen/p\"\n", 1},
		{"业务 import 他服业务包拦截", "apps/ceis/internal/app3.go", "package ceis\n\nimport _ \"example.com/demo/apps/ogcp/controller\"\n", 1},
		{"业务 import 他服 proto 允许", "apps/ceis/internal/app4.go", "package ceis\n\nimport _ \"example.com/demo/internal/pb/ogcp\"\n", 0},
		{"业务 import 他服 api 允许", "apps/ceis/internal/app5.go", "package ceis\n\nimport _ \"example.com/demo/apps/ogcp/api\"\n", 0},
		{"业务 import gen/p 允许", "apps/ceis/internal/app6.go", "package ceis\n\nimport _ \"example.com/demo/internal/gen/p\"\n", 0},
		{"同服子包互引允许", "apps/ceis/internal/state/s.go", "package state\n\nimport _ \"example.com/demo/apps/ceis/internal\"\n", 0},
		{"业务 import common 允许", "apps/ceis/internal/app7.go", "package ceis\n\nimport _ \"example.com/demo/internal/common\"\n", 0},

		{"gen/p import 业务包拦截", "apps/ceis/internal/gen/p/x.go", "package p\n\nimport _ \"example.com/demo/apps/ceis/internal/service/session\"\n", 1},
		{"gen/p import 他 app 拦截", "apps/ceis/internal/gen/p/y.go", "package p\n\nimport _ \"example.com/demo/apps/ogcp/internal/service/session\"\n", 1},
		{"gen/p import proto 允许", "apps/ceis/internal/gen/p/z.go", "package p\n\nimport _ \"example.com/demo/internal/pb/ceis\"\n", 0},
		{"gen/p import api 允许", "apps/ceis/internal/gen/p/w.go", "package p\n\nimport _ \"example.com/demo/apps/ceis/api\"\n", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for k, v := range base {
				files[k] = v
			}
			files[c.file] = c.src
			root := writeProject(t, files)
			v, err := checkIsolation(root)
			if err != nil {
				t.Fatal(err)
			}
			if len(v) != c.want {
				t.Fatalf("violations = %v, want %d", v, c.want)
			}
		})
	}
}
