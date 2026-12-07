package main

import (
	"fmt"
	"os"

	"github.com/lucas-sw/prism/internal/gen"
)

// cmdGenV1 实现 prism gen：proto/ → gen/ + 缺失的 services/ 骨架。
func cmdGenV1(args []string) int {
	for _, a := range args {
		switch a {
		case "-v", "--verbose":
			// 详细输出由 Pipeline 统一打印。
		default:
			fmt.Fprintf(os.Stderr, "✗ 未知参数 %q\n", a)
			return 2
		}
	}
	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "✗", err)
		return 1
	}
	if err := gen.Run(root); err != nil {
		fmt.Fprintln(os.Stderr, "✗ gen 失败:", err)
		return 1
	}
	return 0
}
