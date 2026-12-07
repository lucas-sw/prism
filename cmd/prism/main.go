package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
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
  prism init [dir] [-m|--module <go-module>]
                                          初始化工程骨架
                                          dir 是落盘目录（默认 .）；-m 省略时取目录名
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

示例:
  prism init                       在当前目录初始化
  prism init opss                  创建 ./opss 并在其中初始化
  prism init opss -m example.com/opss   目录与模块可分别指定

目录约定:
  configs/<group>/<group>.proto    消息定义
  configs/<group>/<group>.server.toml / .client.toml   编译期契约
  prism.toml                       运行期配置（日志、各服务地址、缓存）
`)
}

// cmdInit 初始化工程骨架：prism init [dir] [-m|--module <go-module>]。
//
// 不用标准 flag 包解析：flag 遇到第一个位置参数就停止，`prism init opss -m x`
// 会被当成三个位置参数。这里手写解析，flag 与位置参数可以任意顺序出现。
func cmdInit(args []string) int {
	parsed, err := parseInitArgs(args)
	if err != nil {
		if errors.Is(err, errHelpRequested) {
			printInitUsage(os.Stdout)
			return 0
		}
		fmt.Fprintln(os.Stderr, "✗", err)
		fmt.Fprintln(os.Stderr, "  用法: prism init [dir] [-m|--module <go-module>]")
		return 2
	}

	opt := initOptions{
		Root:      parsed.dir,
		Module:    parsed.module,
		ModuleSet: parsed.moduleSet,
		Proto:     parsed.proto,
		TOML:      parsed.toml,
		Out:       os.Stdout,
	}
	if err := runInit(opt); err != nil {
		fmt.Fprintln(os.Stderr, "✗ init 失败:", err)
		return 1
	}
	return 0
}

// errHelpRequested 表示用户显式要求看帮助（不是错误）。
var errHelpRequested = errors.New("help requested")

// initArgs 是解析后的 init 参数。
type initArgs struct {
	dir       string
	module    string
	moduleSet bool
	proto     string
	toml      string
}

// parseInitArgs 解析 `prism init [dir] [-m|--module <go-module>]`。
//
// 规则：最多一个位置参数（目录）；-m/--module、-proto、-toml 可出现在任意位置；
// 未知 flag 直接报错，不静默忽略。
func parseInitArgs(args []string) (initArgs, error) {
	out := initArgs{dir: "."}
	var positional []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" {
			positional = append(positional, args[i+1:]...)
			break
		}
		if arg == "-h" || arg == "--help" || arg == "-help" {
			return out, errHelpRequested
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			positional = append(positional, arg)
			continue
		}

		name, value, hasValue := strings.Cut(arg, "=")
		takeValue := func() (string, error) {
			if hasValue {
				return value, nil
			}
			if i+1 >= len(args) {
				return "", fmt.Errorf("%s 缺少取值", name)
			}
			i++
			return args[i], nil
		}

		switch name {
		case "-m", "--module", "-module":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.module, out.moduleSet = v, true
		case "-proto", "--proto":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.proto = v
		case "-toml", "--toml":
			v, err := takeValue()
			if err != nil {
				return out, err
			}
			out.toml = v
		default:
			return out, fmt.Errorf("未知参数 %q", name)
		}
	}

	switch len(positional) {
	case 0:
	case 1:
		out.dir = positional[0]
	default:
		return out, fmt.Errorf("只能指定一个目录，得到 %d 个：%v", len(positional), positional)
	}
	return out, nil
}

// printInitUsage 打印 init 子命令的帮助。
func printInitUsage(w io.Writer) {
	fmt.Fprint(w, `用法: prism init [dir] [-m|--module <go-module>]

  dir                 工程落盘目录，默认 .（不存在则创建）
  -m, --module        写进 go.mod 的 module；省略时取目录基名，
                      已有 go.mod 时沿用其 module
  -proto, -toml       只选定 configs/ 下的部分契约（默认全部扫描）

示例:
  prism init                              在当前目录初始化
  prism init opss                         在 ./opss 初始化（目录不存在则创建）
  prism init ./services/opss              多级目录同样适用
  prism init opss -m example.com/opss     目录与 module 分别指定
  prism init opss -m github.com/acme/opss 模块路径带域名
`)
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
