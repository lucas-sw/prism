package main

import (
	"flag"
	"fmt"
	"os"
)

func main() {
	descriptor := flag.String("descriptor", "", "path to FileDescriptorSet produced by protoc -o")
	config := flag.String("config", "", "path to protocol route table (default: <proto dir>/<proto name>.toml)")
	role := flag.String("role", "", "generate the given side(s): client|server|client,server (default: all declared roles)")
	out := flag.String("out", ".", "project root (generated into <root>/gen/...)")
	assets := flag.Bool("assets", true, "write prism_test/schema.json and default flow")
	module := flag.String("module", "", "Go module path of the project (default: inferred from go_package)")
	apiOnly := flag.Bool("api-only", false, "only emit protocol glue merged into -api-file (directory-as-service layout)")
	apiPkg := flag.String("api-package", "", "package name for the merged api file, e.g. ceisapi")
	apiFile := flag.String("api-file", "prism.pb.go", "merged api file name when -api-only is set")
	apiMsgImport := flag.String("api-msg-import", "", "derived role: import path of the base protocol message package")
	apiMsgAlias := flag.String("api-msg-alias", "", "derived role: package alias of the base protocol message package")
	verbose := flag.Bool("v", false, "print every file action")
	layers := flag.Bool("layers", false, "generate four-layer layout: controller/<group>, service/<group>, api.go, app_gen.go")
	app := flag.String("app", "", "app directory name for -layers mode")
	appPkg := flag.String("app-package", "", "Go package name for -layers mode (defaults to sanitized -app)")
	protoImport := flag.String("proto-import", "", "import path of generated protocol package for -layers mode")
	flag.Parse()

	if *descriptor == "" {
		fmt.Fprintln(os.Stderr, "usage: protoc-gen-prism -descriptor <file.pb> [-config <ceis.toml>] [-role client|server] [-out gen] [-v]")
		os.Exit(2)
	}
	if err := RunGenWith(GenOptions{
		DescriptorPath: *descriptor,
		ConfigPath:     *config,
		OnlyRole:       *role,
		OutDir:         *out,
		Module:         *module,
		APIOnly:        *apiOnly,
		Layers:         *layers,
		AppName:        *app,
		AppPackage:     *appPkg,
		ProtoImport:    *protoImport,
		APIPackage:     *apiPkg,
		APIFile:        *apiFile,
		APIMsgImport:   *apiMsgImport,
		APIMsgAlias:    *apiMsgAlias,
		Assets:         *assets,
		Verbose:        *verbose,
	}); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
