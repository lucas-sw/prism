package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// proxyConfig 是用户级配置（~/.config/prism/config.toml）。
//
// Proxy 表示 prism 自身模块从哪里获取：
//   - 空：默认 GitHub（github.com/lucas-sw/prism），生成工程不写 replace
//   - 本地目录：生成 go.mod 时写入 replace，适合内网离线
//   - http(s) 地址：视为 Go 模块代理，提示用 GOPROXY 拉取
//
// 刻意不内置任何具体代理地址：由使用者通过 `prism proxy` 自行指定。
type proxyConfig struct {
	Proxy string `toml:"proxy"`
}

// configPath 返回用户级配置文件路径。
func configPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf(
			"[proxy:config] 无法定位用户配置目录: %w -> Hint: 设置 XDG_CONFIG_HOME（Linux）或 HOME 环境变量", err)
	}
	return filepath.Join(dir, "prism", "config.toml"), nil
}

// loadProxy 读取已配置的模块来源；未配置或文件不存在时返回空串。
func loadProxy() (string, error) {
	path, err := configPath()
	if err != nil {
		return "", err
	}
	var c proxyConfig
	if _, err := toml.DecodeFile(path, &c); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", nil
		}
		return "", fmt.Errorf("读取 %s: %w", path, err)
	}
	return strings.TrimSpace(c.Proxy), nil
}

// saveProxy 写入配置；value 为空表示清除。
func saveProxy(value string) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf(
			"[proxy:write] 无法创建配置目录 %s: %w -> Hint: 该目录不可写时设置 XDG_CONFIG_HOME 指向可写目录，例如 XDG_CONFIG_HOME=$HOME/.config 或 /tmp/prism-config",
			filepath.Dir(path), err)
	}
	c := proxyConfig{Proxy: value}
	var b strings.Builder
	b.WriteString("# prism 用户级配置：prism 自身模块从哪里获取。\n")
	b.WriteString("# 留空（或不配置本文件）表示默认使用 GitHub：github.com/lucas-sw/prism\n")
	b.WriteString("# 本地目录：生成工程时写入 replace；http(s) 地址：视为 Go 模块代理（GOPROXY）。\n")
	fmt.Fprintf(&b, "proxy = %q\n", c.Proxy)
	return writeFile(path, []byte(b.String()))
}

// isLocalDir 判断取值是否是存在的本地目录。
func isLocalDir(v string) bool {
	if v == "" {
		return false
	}
	info, err := os.Stat(v)
	return err == nil && info.IsDir()
}

// isModuleProxyURL 判断取值是否像 Go 模块代理地址。
func isModuleProxyURL(v string) bool {
	return strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://")
}

// cmdProxy 实现 `prism proxy` 子命令。
func cmdProxy(args []string) int {
	if len(args) > 0 && (args[0] == "--unset" || args[0] == "-u" || args[0] == "unset") {
		if err := saveProxy(""); err != nil {
			fmt.Fprintln(os.Stderr, "清除失败:", err)
			return 1
		}
		fmt.Println("✓ 已清除 proxy 配置，恢复默认（GitHub: github.com/lucas-sw/prism）")
		return 0
	}

	if len(args) == 0 {
		cur, err := loadProxy()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		path, _ := configPath()
		fmt.Printf("配置文件  %s\n", path)
		if cur == "" {
			fmt.Println("模块来源  (未设置) → 默认 GitHub: github.com/lucas-sw/prism")
		} else if isLocalDir(cur) {
			fmt.Printf("模块来源  %s  （本地目录，生成工程时写入 replace）\n", cur)
		} else if isModuleProxyURL(cur) {
			fmt.Printf("模块来源  %s  （Go 模块代理，按 GOPROXY 使用）\n", cur)
		} else {
			fmt.Printf("模块来源  %s  （本地目录不存在，请修正）\n", cur)
		}
		return 0
	}

	if len(args) > 1 || strings.HasPrefix(args[0], "-") {
		fmt.Fprintln(os.Stderr, "用法: prism proxy [<本地目录> | <http(s) 代理地址>] | prism proxy --unset")
		return 2
	}

	value := strings.TrimSpace(args[0])
	switch {
	case isLocalDir(value):
		abs, err := filepath.Abs(value)
		if err != nil {
			abs = value
		}
		if !fileExists(filepath.Join(abs, "go.mod")) {
			fmt.Fprintf(os.Stderr, "%s 下没有 go.mod，不像是 prism 源码目录\n", abs)
			return 1
		}
		value = abs
	case isModuleProxyURL(value):
		// 原样保存即可
	default:
		fmt.Fprintf(os.Stderr, "无法识别 %q：请给存在的本地目录，或 http(s) 开头的模块代理地址\n", value)
		return 2
	}

	if err := saveProxy(value); err != nil {
		fmt.Fprintln(os.Stderr, "写入失败:", err)
		return 1
	}
	fmt.Printf("✓ 已设置 proxy = %s\n", value)
	if isLocalDir(value) {
		fmt.Println("  之后 prism init 会在 go.mod 写入 replace 指向该目录")
	} else {
		fmt.Printf("  之后请确保 go 使用该模块代理：go env -w GOPROXY=%s\n", value)
	}
	return 0
}
