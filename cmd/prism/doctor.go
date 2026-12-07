package main

import (
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

type check struct {
	name     string
	required bool
	hint     string
	probe    func() (string, error)
	fix      []string // 安装命令
}

func checks() []check {
	return []check{
		{
			name:     "go",
			required: true,
			hint:     "安装 Go 1.21+：https://go.dev/dl/",
			probe: func() (string, error) {
				out, err := exec.Command("go", "version").Output()
				if err != nil {
					return "", err
				}
				ver := strings.TrimSpace(string(out))
				if err := checkVersionAtLeast(ver, minGoVersion, "go"); err != nil {
					return ver, err
				}
				return ver, nil
			},
		},
		{
			name:     "protoc",
			required: true,
			hint:     "安装 protobuf 编译器（需 >= 3.3.0）：brew install protobuf / apt install protobuf-compiler",
			probe: func() (string, error) {
				out, err := exec.Command("protoc", "--version").Output()
				if err != nil {
					return "", err
				}
				ver := strings.TrimSpace(string(out))
				if err := checkVersionAtLeast(ver, minProtocVersion, "protoc"); err != nil {
					return ver, err
				}
				// 满足硬下限但低于 protobuf 官方维护窗口：提示升级，不算失败。
				if same, _ := minAccepted(ver, recommendedProtocVersion); !same {
					ver += fmt.Sprintf("（protobuf 官方推荐 >= %s，可按需升级）", recommendedProtocVersion)
				}
				return ver, nil
			},
		},
		{
			name:     "protoc-gen-go",
			required: true,
			hint:     "go install google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0",
			probe: func() (string, error) {
				p, err := exec.LookPath("protoc-gen-go")
				if err != nil {
					return "", err
				}
				out, _ := exec.Command(p, "--version").Output()
				if ver := strings.TrimSpace(string(out)); ver != "" {
					if err := checkVersionAtLeast(ver, minProtocGenGoVer, "protoc-gen-go"); err != nil {
						return ver + "  " + p, err
					}
					return ver + "  " + p, nil
				}
				return p, nil
			},
			fix: []string{"go", "install", "google.golang.org/protobuf/cmd/protoc-gen-go@v1.31.0"},
		},
		{
			name:     "protoc-gen-prism",
			required: true,
			hint:     "go install github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest",
			probe: func() (string, error) {
				p, err := exec.LookPath("protoc-gen-prism")
				if err != nil {
					return "", err
				}
				return p, nil
			},
			fix: []string{"go", "install", "github.com/lucas-sw/prism/cmd/protoc-gen-prism@latest"},
		},
		{
			// 只展示 prism 自身模块从哪里取，不阻断 doctor：
			// 未配置时默认 GitHub；配置为本地目录或模块代理时给出可用性判断。
			name:     "prism 模块来源",
			required: false,
			hint:     "用 prism proxy <本地目录|模块代理地址> 指定；默认 GitHub",
			probe:    probeModuleSource,
		},
		{
			name:     "GOPATH/bin 在 PATH 中",
			required: false,
			hint:     "export PATH=$PATH:$(go env GOPATH)/bin",
			probe: func() (string, error) {
				gp, err := exec.Command("go", "env", "GOPATH").Output()
				if err != nil {
					return "", err
				}
				bin := filepath.Join(strings.TrimSpace(string(gp)), "bin")
				for _, d := range filepath.SplitList(os.Getenv("PATH")) {
					if d == bin {
						return bin, nil
					}
				}
				return bin, fmt.Errorf("未在 PATH 中")
			},
		},
	}
}

func runDoctor(install bool) int {
	fmt.Printf("prism doctor  (%s/%s, go %s)\n\n", runtime.GOOS, runtime.GOARCH, runtime.Version())

	failed := 0
	for _, c := range checks() {
		out, err := c.probe()
		if err == nil {
			fmt.Printf("  ✓ %-22s %s\n", c.name, out)
			continue
		}
		mark := "✗"
		if !c.required {
			mark = "!"
		} else {
			failed++
		}
		fmt.Printf("  %s %-22s %v\n", mark, c.name, err)
		fmt.Printf("      %s\n", c.hint)
		if len(c.fix) > 0 {
			if install {
				fmt.Printf("      → 执行: %s\n", strings.Join(c.fix, " "))
				cmd := exec.Command(c.fix[0], c.fix[1:]...)
				cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
				if err := cmd.Run(); err != nil {
					fmt.Printf("      ✗ 安装失败: %v\n", err)
				} else {
					fmt.Printf("      ✓ 已安装\n")
				}
			} else {
				fmt.Printf("      → 修复: %s\n", strings.Join(c.fix, " "))
			}
		}
	}

	fmt.Println()
	if failed > 0 {
		fmt.Printf("有 %d 项必需工具缺失。按提示安装，或执行 prism doctor -install 自动补齐。\n", failed)
		return 1
	}
	fmt.Println("环境就绪，可以开始生成代码。")
	return 0
}

// probeModuleSource 展示 prism 自身模块来源，并给出可用性判断。
// 该项不阻断 doctor：未配置时只说明默认走 GitHub。
func probeModuleSource() (string, error) {
	src, err := loadProxy()
	if err != nil {
		return "", err
	}
	if src == "" {
		return "默认 GitHub (github.com/lucas-sw/prism)", nil
	}
	if isLocalDir(src) {
		if !fileExists(filepath.Join(src, "go.mod")) {
			return src, fmt.Errorf("本地目录缺少 go.mod")
		}
		return "本地目录 " + src, nil
	}
	if isModuleProxyURL(src) {
		if err := probeHTTP(src); err != nil {
			return src, fmt.Errorf("不可达: %v", err)
		}
		return src + "（可达）", nil
	}
	return src, fmt.Errorf("取值无法识别（既不是本地目录，也不是 http(s) 地址）")
}

// probeHTTP 对模块代理做一次轻量探测；任意 HTTP 状态码都视为可达。
func probeHTTP(u string) error {
	c := &http.Client{Timeout: 3 * time.Second}
	resp, err := c.Get(u)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	return nil
}

// 版本下限：只声明最低要求，不限制上限。
// 版本下限：只声明最低要求，不限制上限。取值来自实测，不是拍脑袋：
//   - protoc 3.3.0：--go_opt 自 3.3 引入，3.2.0 及以下报 "Unknown flag: --go_opt"
//   - protoc-gen-go v1.31.0：与 go.mod 的 protobuf runtime 对齐
//   - go 1.21：log/slog 自 1.21 引入
//
// 硬性检查用「能工作」的下限；protobuf 官方另有一条更严的推荐线
// （见 https://protobuf.dev/support/version-support/：protoc 当前支持 36.x、
// 维护版 33.x），作为建议在输出里单独提示，不作为失败条件。
const (
	minGoVersion      = "1.21"
	minProtocVersion  = "3.3"
	minProtocGenGoVer = "v1.31.0"

	// recommendedProtocVersion 是 protobuf 官方维护窗口的下限（仅供参考）。
	recommendedProtocVersion = "33.0"
)

// parseVersion 提取版本号中第一段形如 1.21 / 3.21.12 / v1.31.0 的数字序列。
// 支持 go1.21.5、libprotoc 3.21.12、protoc-gen-go v1.31.0 等写法。
func parseVersion(s string) []int {
	for _, tok := range strings.Fields(s) {
		tok = strings.TrimPrefix(tok, "v")
		tok = strings.TrimPrefix(tok, "go")
		var nums []int
		for _, part := range strings.Split(tok, ".") {
			n := 0
			digits := 0
			for _, r := range part {
				if r < '0' || r > '9' {
					break
				}
				n = n*10 + int(r-'0')
				digits++
			}
			if digits == 0 {
				nums = nil
				break
			}
			nums = append(nums, n)
		}
		if len(nums) >= 2 {
			return nums
		}
	}
	return nil
}

// versionAtLeast 判断 got 是否 >= want（按点分段比较，缺失段视为 0）。
func versionAtLeast(got []int, want string) bool {
	w := parseVersion(want)
	if len(got) == 0 || len(w) == 0 {
		return false
	}
	for i := 0; i < len(w); i++ {
		g := 0
		if i < len(got) {
			g = got[i]
		}
		if g > w[i] {
			return true
		}
		if g < w[i] {
			return false
		}
	}
	return true
}

// minAccepted 判断版本是否达到某条线；用于「建议」性质的比较。
func minAccepted(raw, line string) (bool, error) {
	got := parseVersion(raw)
	if len(got) == 0 {
		return true, nil // 无法解析时不打扰
	}
	return versionAtLeast(got, line), nil
}

// checkVersionAtLeast 返回版本过低的错误；解析不出时按通过处理（不误伤自定义版本串）。
func checkVersionAtLeast(raw, min, tool string) error {
	got := parseVersion(raw)
	if len(got) == 0 {
		return nil
	}
	if versionAtLeast(got, min) {
		return nil
	}
	return fmt.Errorf("%s 版本低于最低要求 %s", tool, min)
}
