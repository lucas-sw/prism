package main

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/internal/generate/ir"
)

// cmdTree 打印工程目录视图：分组 → 服务 → 文件归属。
//
// 只读，不修改任何文件。目的是让「哪个文件是生成的、哪个是手写的、
// 这个服务属于哪个协议分组」一眼可见。
func cmdTree(args []string) int {
	if len(args) > 0 && (args[0] == "-h" || args[0] == "--help") {
		fmt.Println(`用法: prism tree

列出 proto/ 的分组、每个分组下的服务与其监听/拨号地址，
以及 app/（生成物）与 services/（手写为主）的文件归属。`)
		return 0
	}

	root, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ 读取当前目录失败: %v\n", err)
		return 1
	}
	proj, err := ir.Build(root)
	if err != nil {
		fmt.Fprintf(os.Stderr, "✗ 契约解析失败: %v\n", err)
		return 1
	}

	fmt.Printf("%s  (module %s)\n", filepath.Base(root), proj.Module)

	// proto/：按分组聚合服务。
	groups := map[string][]ir.Service{}
	for _, svc := range proj.Services {
		group := filepath.Base(filepath.Dir(svc.Proto))
		groups[group] = append(groups[group], svc)
	}
	names := make([]string, 0, len(groups))
	for g := range groups {
		names = append(names, g)
	}
	sort.Strings(names)

	fmt.Println("├── proto/                 契约（唯一事实来源）")
	for i, g := range names {
		branch := "├──"
		if i == len(names)-1 {
			branch = "└──"
		}
		fmt.Printf("│   %s %-12s ", branch, g+"/")
		var svcs []string
		for _, svc := range groups[g] {
			svcs = append(svcs, fmt.Sprintf("%s(%s :%s)", svc.Name, svc.Role, port(svc.Addr)))
		}
		fmt.Println(strings.Join(svcs, ", "))
	}

	// app/：生成物，每次 generate 覆盖。
	fmt.Println("├── app/                   生成物（每次 generate 覆盖）")
	for _, sub := range listDirs(filepath.Join(root, "app")) {
		fmt.Printf("│   ├── %-10s %d 个文件\n", sub+"/", countFiles(filepath.Join(root, "app", sub)))
	}

	// services/：首次生成骨架，之后手写为主。
	fmt.Println("└── services/              手写（首次生成骨架，之后不覆盖）")
	for _, svc := range proj.Services {
		dir := filepath.Join(root, "services", svc.Name)
		files := listFiles(dir)
		if len(files) == 0 {
			continue
		}
		fmt.Printf("    ├── %-16s %s\n", svc.Name+"/", strings.Join(files, " "))
	}

	if n := len(proj.Services); n > 0 {
		fmt.Printf("\n共 %d 个协议分组、%d 个服务\n", len(groups), n)
	}
	return 0
}

// port 从 host:port 里取出端口。
func port(addr string) string {
	if i := strings.LastIndex(addr, ":"); i >= 0 {
		return addr[i+1:]
	}
	return addr
}

// listDirs 返回目录下的子目录名（排序）。
func listDirs(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// listFiles 返回目录下的文件名（排序，忽略子目录）。
func listFiles(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			out = append(out, e.Name())
		}
	}
	sort.Strings(out)
	return out
}

// countFiles 递归统计目录下的文件数。
func countFiles(dir string) int {
	n := 0
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return nil
	})
	return n
}
