package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

type check struct {
	name     string
	required bool
	hint     string
	probe    func() (string, error)
	fix      []string // 安装命令
}

func checks() []check {
	return []check{
		{
			name:     "go",
			required: true,
			hint:     "安装 Go 1.21+：https://go.dev/dl/",
			probe: func() (string, error) {
				out, err := exec.Command("go", "version").Output()
				return strings.TrimSpace(string(out)), err
			},
		},
		{
			name:     "protoc",
			required: true,
			hint:     "安装 protobuf 编译器：brew install protobuf / apt install protobuf-compiler",
			probe: func() (string, error) {
				out, err := exec.Command("protoc", "--version").Output()
				return strings.TrimSpace(string(out)), err
			},
		},
		{
			name:     "protoc-gen-go",
			required: true,
			hint:     "go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0",
			probe: func() (string, error) {
				p, err := exec.LookPath("protoc-gen-go")
				if err != nil {
					return "", err
				}
				return p, nil
			},
			fix: []string{"go", "install", "google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0"},
		},
		{
			name:     "protoc-gen-prism",
			required: true,
			hint:     "go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest",
			probe: func() (string, error) {
				p, err := exec.LookPath("protoc-gen-prism")
				if err != nil {
					return "", err
				}
				return p, nil
			},
			fix: []string{"go", "install", "github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest"},
		},
		{
			name:     "GOPATH/bin 在 PATH 中",
			required: false,
			hint:     "export PATH=$PATH:$(go env GOPATH)/bin",
			probe: func() (string, error) {
				gp, err := exec.Command("go", "env", "GOPATH").Output()
				if err != nil {
					return "", err
				}
				bin := filepath.Join(strings.TrimSpace(string(gp)), "bin")
				for _, d := range filepath.SplitList(os.Getenv("PATH")) {
					if d == bin {
						return bin, nil
					}
				}
				return bin, fmt.Errorf("未在 PATH 中")
			},
		},
	}
}

func runDoctor(install bool) int {
	fmt.Printf("prism doctor  (%s/%s, go %s)\n\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	failed := 0
	for _, c := range checks() {
		out, err := c.probe()
		if err == nil {
			fmt.Printf("  ✓ %-22s %s\n", c.name, out)
			continue
		}
		mark := "✗"
		if !c.required {
			mark = "!"
		} else {
			failed++
		}
		fmt.Printf("  %s %-22s %v\n", mark, c.name, err)
		fmt.Printf("      %s\n", c.hint)
		if len(c.fix) > 0 {
			if install {
				fmt.Printf("      → 执行: %s\n", strings.Join(c.fix, " "))
				cmd := exec.Command(c.fix[0], c.fix[1:]...)
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				if err := cmd.Run(); err != nil {
					fmt.Printf("      ✗ 安装失败: %v\n", err)
				} else {
					fmt.Printf("      ✓ 已安装\n")
				}
			} else {
				fmt.Printf("      → 修复: %s\n", strings.Join(c.fix, " "))
			}
		}
	}

	fmt.Println()
	if failed > 0 {
		fmt.Printf("有 %d 项必需工具缺失。按提示安装，或执行 prism doctor -install 自动补齐。\n", failed)
		return 1
	}
	fmt.Println("环境就绪，可以开始生成代码。")
	return 0
}
