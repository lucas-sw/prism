package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	descriptor := flag.String("descriptor", "", "path to FileDescriptorSet produced by protoc -o")
	config := flag.String("config", "", "path to protocol route table (default: <proto dir>/<proto name>.toml)")
	role := flag.String("role", "", "generate one side only: client|server (default: all declared roles)")
	out := flag.String("out", ".", "project root (generated into <root>/gen/...)")
	assets := flag.Bool("assets", true, "write prism_test/schema.json and default flow")
	module := flag.String("module", "", "Go module path of the project (default: inferred from go_package)")
	verbose := flag.Bool("v", false, "print every file action")
	flag.Parse()

	if *descriptor == "" {
		fmt.Fprintln(os.Stderr, "usage: protoc-gen-prism -descriptor <file.pb> [-config <ceis.toml>] [-role client|server] [-out gen] [-v]")
		os.Exit(2)
	}
	if err := RunGen(*descriptor, *config, *role, *out, *module, *assets, *verbose); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
