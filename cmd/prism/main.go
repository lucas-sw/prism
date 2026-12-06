// prism 是框架的命令行工具：环境自检、生成编排。
//
//	prism doctor   检查并报告工具链状态
//	prism version  打印版本
package main

import (
	"flag"
	"fmt"
	"os"
)

var version = "dev"

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	switch os.Args[1] {
	case "doctor":
		fs := flag.NewFlagSet("doctor", flag.ExitOnError)
		fix := fs.Bool("install", false, "自动安装缺失的 protoc-gen-go")
		_ = fs.Parse(os.Args[2:])
		os.Exit(runDoctor(*fix))
	case "version":
		fmt.Println("prism", version)
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `prism — 声明式物联网通讯框架

用法:
  prism doctor [-install]   检查工具链；-install 自动补齐 protoc-gen-go
  prism version             打印版本

说明:
  代码生成器为 protoc-gen-prism，装好后由 protoc 调用：
    go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest
`)
}
