package main

import (
	"flag"
	"fmt"
	"os"
)

// version 由构建时通过 -ldflags -X 注入（见 Makefile 与 docs/RELEASE.md）。
// 未注入时回退到本值，用于 `go install` 等无法传 ldflags 的场景。
var (
	version = "0.0.5"
	// commit 与 buildTime 同样由构建注入，缺省为空。
	commit    = ""
	buildTime = ""
)

func main() { os.Exit(run(os.Args[1:])) }

func run(args []string) int {
	if len(args) == 0 {
		usage()
		return 2
	}
	switch args[0] {
	case "init":
		return cmdInit(args[1:])
	case "add":
		return cmdAdd(args[1:])
	case "gen":
		return cmdGen(args[1:])
	case "check":
		return cmdCheck(args[1:])
	case "doctor":
		return cmdDoctor(args[1:])
	case "proxy":
		return cmdProxy(args[1:])
	case "doc":
		return cmdDoc(args[1:])
	case "config":
		return cmdConfig(args[1:])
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
	fmt.Fprint(os.Stderr, `prism — 目录即服务的多服务编排器

用法:
  prism init <module>                     初始化工程骨架
  prism add <name> --role=server|client    新增服务（apps/<name>/）
                [--cache] [--addr=host:port] [--proto <base>]
  prism gen                               生成协议代码并装配全部服务
  prism check                             校验服务隔离红线
  prism doctor [-install]                 检查工具链（protoc / protoc-gen-go / protoc-gen-prism）
  prism proxy [<目录> | <代理地址>]        设置 prism 自身模块来源（默认 GitHub）
  prism proxy --unset                     清除设置，恢复默认
  prism doc web [-addr host:port]         启动内置文档服务（默认 127.0.0.1:8099）
  prism doc export <目录>                  导出文档为静态站点
  prism config check [-dir config]        校验 config/ 下的契约
  prism version                           打印版本

目录约定:
  proto/<svc>/<svc>.proto   消息定义
  proto/<svc>/<svc>.toml    编译期契约（role / routes / cache）
  prism.toml                运行期配置（日志、各服务地址、缓存）
`)
}

// cmdInit 初始化工程骨架。
func cmdInit(args []string) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	dir := fs.String("dir", ".", "目标工程目录（默认当前目录）")
	protoPath := fs.String("proto", "", "指定 configs 下的 proto 文件（默认自动扫描）")
	tomlPath := fs.String("toml", "", "指定 configs 下的 toml 契约（默认自动扫描）")
	module := fs.String("module", "", "Go 模块路径（默认取目录名）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	// 兼容旧用法：prism init <module>
	if fs.NArg() > 0 && *module == "" {
		*module = fs.Arg(0)
	}

	opt := initOptions{
		Root:   *dir,
		Module: *module,
		Proto:  *protoPath,
		TOML:   *tomlPath,
	}
	if err := runInit(opt); err != nil {
		fmt.Fprintln(os.Stderr, "✗ init 失败:", err)
		return 1
	}
	return 0
}

// cmdAdd 新增协议目录。
func cmdAdd(args []string) int {
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "用法: prism add <name> --role=server|client")
		return 2
	}
	name := args[0]
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	role := fs.String("role", "server", "server|client")
	cache := fs.Bool("cache", false, "启用该服务的本地缓存")
	addr := fs.String("addr", "", "监听地址或拨号地址（留空按角色生成默认值）")
	base := fs.String("proto", "", "派生服务：复用已有服务的协议目录，如 --proto ceis")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *role != "server" && *role != "client" {
		fmt.Fprintf(os.Stderr, "role 必须是 server 或 client，得到 %q\n", *role)
		return 2
	}
	if err := scaffoldAdd(".", name, *role, *cache, *addr, *base); err != nil {
		fmt.Fprintln(os.Stderr, "add 失败:", err)
		return 1
	}
	return 0
}

// cmdGen 执行完整生成。
func cmdGen(args []string) int {
	fs := flag.NewFlagSet("gen", flag.ContinueOnError)
	root := fs.String("root", ".", "工程根目录")
	verbose := fs.Bool("v", false, "打印详细过程")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if err := generate(*root, *verbose); err != nil {
		fmt.Fprintln(os.Stderr, "gen 失败:", err)
		return 1
	}
	return 0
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

// cmdCheck 校验服务隔离红线。
func cmdCheck(args []string) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	root := fs.String("root", ".", "工程根目录")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	violations, err := checkIsolation(*root)
	if err != nil {
		fmt.Fprintln(os.Stderr, "check 失败:", err)
		return 1
	}
	if len(violations) > 0 {
		for _, v := range violations {
			fmt.Fprintln(os.Stderr, "✗", v)
		}
		fmt.Fprintf(os.Stderr, "\n共 %d 处违反隔离红线\n", len(violations))
		return 1
	}
	fmt.Println("✓ 服务隔离检查通过")
	return 0
}
