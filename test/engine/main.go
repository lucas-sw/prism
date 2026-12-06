package engine

import "os"

// Main 是 prism-test 的命令行入口，由具体项目调用。
func Main() int { return runCLI(os.Args[1:]) }
