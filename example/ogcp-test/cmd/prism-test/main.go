// prism-test：OGCP 协议验收工具。
package main

import (
	"os"

	ogcptest "example.com/ogcp-test"
	"github.com/lucas-sw/prism/test/engine"
)

func main() {
	engine.Register(ogcptest.New())
	os.Exit(engine.Main())
}
