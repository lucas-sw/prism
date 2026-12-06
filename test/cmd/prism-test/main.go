// prism-test 是空壳入口：没有注册任何适配器时用于查看帮助。
package main

import (
	"os"

	"github.com/lucas-sw/prism/test/engine"
)

func main() { os.Exit(engine.Main()) }
