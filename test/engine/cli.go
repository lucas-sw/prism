package engine

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/lucas-sw/prism/pkg/assembly"
)

func usage() {
	fmt.Fprint(os.Stderr, `prism-test — Prism 协议验收工具

  run    -flow <json> [-adapters a,b] [-addr host:port] [-timeout 30]
  list   [-adapters a,b]
  serve  [-addr 127.0.0.1:19600]

适配器由项目自己注册（engine.Register），因此需要把项目链接进本二进制。
`)
}

func cmdList(args []string) int {
	fs := flag.NewFlagSet("list", flag.ExitOnError)
	_ = fs.Parse(args)

	as := Adapters()
	if len(as) == 0 {
		fmt.Println("没有已注册的适配器。请在项目里调用 engine.Register() 并重新构建本工具。")
		return 1
	}
	for _, a := range as {
		fmt.Printf("%s: %d 条命令\n", a.Name(), len(a.Commands()))
		for _, c := range a.Commands() {
			kind := "单向"
			if c.HasReply {
				kind = "等回"
			}
			trig := "单次"
			if c.Periodic != "" {
				trig = "定时 " + c.Periodic
			}
			fmt.Printf("  0x%02X %-10s %-6s %-6s %s\n", c.Code, c.Group, kind, trig, c.Name)
		}
	}
	return 0
}

// runCLI 解析子命令并返回退出码。
func runCLI(args []string) int {
	if len(args) < 1 {
		usage()
		return 2
	}
	switch args[0] {
	case "run":
		return cmdRun(args[1:])
	case "list":
		return cmdList(args[1:])
	case "serve":
		return cmdServe(args[1:])
	default:
		usage()
		return 2
	}
}

func cmdRun(args []string) int {
	fs := flag.NewFlagSet("run", flag.ExitOnError)
	flowPath := fs.String("flow", "", "flow JSON 文件")
	adapterName := fs.String("adapter", "", "适配器名（留空则用唯一一个）")
	addr := fs.String("addr", "127.0.0.1:0", "服务端监听地址")
	clientID := fs.String("client", "TEST-001", "客户端身份")
	timeout := fs.Duration("timeout", 60*time.Second, "整体超时")
	out := fs.String("out", "", "报告输出路径（默认打印到 stdout）")
	_ = fs.Parse(args)

	if *flowPath == "" {
		fmt.Fprintln(os.Stderr, "必须指定 -flow")
		return 2
	}
	flow, err := LoadFlow(*flowPath)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	ad, err := pickAdapter(*adapterName)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}

	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	sig, stop := signal.NotifyContext(ctx, syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	cfg := baseConfig(flow.Topology, *addr, *clientID)
	rep, events, err := Run(sig, RunOptions{
		Adapter: ad, Flow: flow, Addr: *addr, ClientID: *clientID, BaseConfig: cfg,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "运行失败:", err)
		return 1
	}

	printReport(rep)
	if *out != "" {
		writeJSON(*out, map[string]any{"report": rep, "events": events})
	}
	if !rep.OK() {
		return 1
	}
	return 0
}

func cmdServe(args []string) int {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:19600", "工作台监听地址")
	_ = fs.Parse(args)
	fmt.Printf("serve 尚未实现（计划地址 %s）\n", *addr)
	return 1
}

func pickAdapter(name string) (Adapter, error) {
	as := Adapters()
	if len(as) == 0 {
		return nil, fmt.Errorf("没有已注册的适配器")
	}
	if name == "" {
		if len(as) > 1 {
			return nil, fmt.Errorf("有多个适配器，请用 -adapter 指定")
		}
		return as[0], nil
	}
	for _, a := range as {
		if a.Name() == name {
			return a, nil
		}
	}
	return nil, fmt.Errorf("未找到适配器 %q", name)
}

// baseConfig 构造最小运行配置；两端在沙箱里会各自覆盖 role/addr。
func baseConfig(topology, addr, clientID string) assembly.Config {
	role := "server"
	if topology == "client_only" {
		role = "client"
	}
	return assembly.Config{
		Service:  assembly.ServiceConfig{Name: "prism-test", Role: role, Addr: addr, ClientID: clientID},
		Protocol: assembly.ProtocolConfig{Framing: "cmd16", Timeout: 5},
		Log:      assembly.LogConfig{Level: "error"},
	}
}

func printReport(rep *Report) {
	fmt.Printf("\n%s\n\n", rep.Summary())
	fmt.Printf("%-4s %-6s %-8s %-22s %-6s %s\n", "#", "at", "do", "cmd", "status", "detail")
	for _, s := range rep.Steps {
		fmt.Printf("%-4d %-6.1f %-8s %-22s %-6s %s\n",
			s.Index, s.At, s.Do, s.Cmd, s.Status, s.Detail)
	}
	fmt.Println()
	if rep.OK() {
		fmt.Println("✅ 全部通过")
	} else {
		fmt.Printf("❌ %d 项失败\n", rep.Failed)
	}
}

func writeJSON(path string, v any) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return
	}
	data, _ := json.MarshalIndent(v, "", "  ")
	_ = os.WriteFile(path, data, 0o644)
}
