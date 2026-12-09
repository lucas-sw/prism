package main

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"
	"strings"
)

// version 由构建时通过 -ldflags -X 注入（见 Makefile）。
// 未注入时（如 go install <mod>@vX）从模块构建信息里取，避免手写兜底值过期。
var (
	version = ""
	// commit 与 buildTime 同样由构建注入，缺省为空。
	commit    = ""
	buildTime = ""
	// moduleDir 是构建时所在仓库的绝对路径（make cli 注入）。
	// 有它时 prism init 直接写 replace，指向本地源码，做到开箱即用；
	// 发布版没有它，则退回 require 已发布版本。
	moduleDir = ""
	// depVersion 是 prism init 写进生成工程 go.mod 的依赖版本（make cli 注入
	// 最近的 tag，如 v0.2.1）。它必须是仓库里真实存在的 tag：写成从未发布过的
	// v0.0.0（本地 replace 的占位版本）会让别的机器 go mod tidy 直接报
	// "unknown revision v0.0.0"。
	depVersion = "v0.2.4"
)

func init() {
	if version != "" {
		return
	}
	// go install example.com/cmd@v1.2.3 会把版本写进构建信息；
	// 本地 go build 是 "(devel)"，此时给个能看懂的兜底。
	if bi, ok := debug.ReadBuildInfo(); ok && bi.Main.Version != "" && bi.Main.Version != "(devel)" {
		version = strings.TrimPrefix(bi.Main.Version, "v")
		return
	}
	version = "dev"
}

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "init":
		return cmdInitV1(args[1:])
	case "gen":
		return cmdGenV1(args[1:])
	case "tree":
		return cmdTree(args[1:])
	case "check":
		return cmdCheckV1(args[1:])
	case "doctor":
		return cmdDoctor(args[1:])
	case "doc":
		return cmdDoc(args[1:])
	case "version", "-v", "--version":
		fmt.Println("prism", version)
		if commit != "" {
			fmt.Printf("  commit  %s\n", commit)
		}
		if buildTime != "" {
			fmt.Printf("  built   %s\n", buildTime)
		}
		return 0
	case "help", "-h", "--help":
		usage()
		return 0
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", args[0])
		usage()
		return 2
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `prism — 声明式 Protobuf 双端协议框架（V1）

用法:
  prism init [dir] [-m|--module <go-module>]
                          初始化一个开箱可运行的双端工程
  prism gen               扫描 proto/ → 生成 gen/ 并按需创建 services/ 骨架
  prism tree              查看工程目录：分组 / 服务 / 文件归属
  prism check             校验契约与领域隔离红线
  prism doctor [-install] 检查工具链（go / protoc / protoc-gen-go）
  prism doc [web|export]  内置离线文档（默认 http://127.0.0.1:8099）
  prism version           打印版本

示例:
  prism init demo && cd demo && prism gen && go run .

目录约定:
  proto/<group>/*.proto       消息定义（手写）
  proto/<group>/*.toml        契约：1 个 TOML = 1 个服务（含 listen 或 dial）
  proto/<group>/*.spec.toml   纯契约（不含端点），供端点契约 use 复用
  app/pb/                     消息代码与命令号常量（生成）
  app/service/                      跨服务门面 p.Log / p.Cache / p.DB / p.<Service>（生成）
  app/boot/<service>/         编解码装配、路由分发、启停编排（生成）
  services/<service>/         handler.go / api.go / logic.go / store.go（手写，gen 不覆盖）

契约顶层键:
  name use listen dial reconnect timeout proto codec cache db route
  [[route]]: from req resp req_cmd resp_cmd name bind bind_method interval handler

并发能力由线格式决定：cmd32 / envelope 支持多路复用，cmd16 每命令单在途。
`)
}

// cmdDoctor 检查工具链是否就绪。
func cmdDoctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	install := fs.Bool("install", false, "自动安装缺失的 protoc-gen-go / protoc-gen-prism")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	return runDoctor(*install)
}
