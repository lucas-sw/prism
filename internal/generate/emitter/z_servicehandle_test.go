package emitter_test

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lucas-sw/prism/internal/generate/codec"
	"github.com/lucas-sw/prism/internal/generate/emitter"
	"github.com/lucas-sw/prism/internal/generate/ir"
)

// 本文件锁定生成物里的「Service 句柄」形态：
//
//	New/NewWithConfig 只装配，Start 才产生网络副作用，Shutdown 幂等。
//
// 回归背景：早期 Run 把 impl/rt 全放在函数局部变量里，宿主进程既拿不到
// Handler 也拿不到 API，只能等 Run 启动后走全局门面。

// runFileOf 生成并返回 run.go 源码。
func runFileOf(t *testing.T, s ir.Service, p *ir.Project) string {
	t.Helper()
	files := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	src := files["internal/boot/"+s.Name+"/z_run.go"]
	if src == "" {
		t.Fatalf("缺少 run.go")
	}
	assertParses(t, "run.go", src)
	return src
}

// TestZServiceHandleSurface：所有服务都生成句柄 API。
func TestZServiceHandleSurface(t *testing.T) {
	for _, role := range []ir.Role{ir.RoleServer, ir.RoleClient} {
		t.Run(string(role), func(t *testing.T) {
			s := svc(role, "cmd16")
			s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
			p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
			src := runFileOf(t, s, p)

			for _, want := range []string{
				"type Service struct {",
				"func New(logger *slog.Logger) (*Service, error) {",
				"func (s *Service) Run(ctx context.Context) error {",
				"func (s *Service) Stop(ctx context.Context) error {",
			} {
				if !strings.Contains(src, want) {
					t.Fatalf("%s 缺少 %q", role, want)
				}
			}
			// 只允许这两个方法：不得再出现 Start/Shutdown/DefaultConfig/NewWithConfig。
			for _, banned := range []string{
				"func (s *Service) Start(", "func (s *Service) Shutdown(",
				"func DefaultConfig(", "func NewWithConfig(",
			} {
				if strings.Contains(src, banned) {
					t.Fatalf("%s 不应再生成 %q", role, banned)
				}
			}
			// 包级 Run 必须是薄封装：New + Service.Run。
			run := src[strings.Index(src, "func Run("):]
			for _, want := range []string{"s, err := New(logger)", "return s.Run(ctx)"} {
				if !strings.Contains(run, want) {
					t.Fatalf("Run 应调用 %q", want)
				}
			}
		})
	}
}

// TestZServiceHandlePublicAPI：public 服务有 API 字段并注入门面；非 public 没有。
func TestZServiceHandlePublicAPI(t *testing.T) {
	pub := svc(ir.RoleServer, "cmd16")
	r := route("Notify", ir.RoleClient, false, 0x02, 0x82)
	r.Public = true
	pub.Routes = []ir.Route{r}
	pubP := &ir.Project{Module: "example.com/demo", Services: []ir.Service{pub}, Protos: []string{"/p/echo.proto"}}
	pubSrc := runFileOf(t, pub, pubP)

	for _, want := range []string{"API     *", "s.API = ", ".NewAPI(impl)", "= nil"} {
		if !strings.Contains(pubSrc, want) {
			t.Fatalf("public 服务缺少 %q", want)
		}
	}
	if !strings.Contains(pubSrc, "= s.API") {
		t.Fatal("public 服务应把 API 注入门面")
	}

	plain := svc(ir.RoleServer, "cmd16")
	plain.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	plainP := &ir.Project{Module: "example.com/demo", Services: []ir.Service{plain}, Protos: []string{"/p/echo.proto"}}
	plainSrc := runFileOf(t, plain, plainP)
	if strings.Contains(plainSrc, "\tAPI     *") {
		t.Fatal("非 public 服务不应生成 API 字段")
	}
	if strings.Contains(plainSrc, ".NewAPI(impl)") {
		t.Fatal("非 public 服务不应注入门面")
	}
}

// TestZServiceHandleStartOrdering：Start 必须依次做「暂停 → 注册任务 → 启动 → Once → 恢复」。
func TestZServiceHandleStartOrdering(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	ping := route("Ping", ir.RoleClient, false, 0x01, 0x81)
	hb := route("Heartbeat", ir.RoleServer, false, 0x03, 0x83)
	hb.Kind = ir.KindPeriodic
	hb.Interval = 5 * time.Second
	s.Routes = []ir.Route{ping, hb}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	src := runFileOf(t, s, p)

	body := src[strings.Index(src, "func (s *Service) Run("):]
	body = body[:strings.Index(body, "\n}\n")]
	ordered := []string{
		"Scheduler().Pause()",
		"RegisterTasks(",
		"rt.Start(ctx)",
		"s.runOnce(ctx)",
		"Scheduler().Resume()",
		"case <-ctx.Done():",
		"case <-s.stopCh:",
		"s.Stop(stopCtx)",
	}
	last := -1
	for _, want := range ordered {
		idx := strings.Index(body, want)
		if idx < 0 {
			t.Fatalf("Run 缺少 %q", want)
		}
		if idx < last {
			t.Fatalf("Run 顺序错误：%q 出现在更早的位置", want)
		}
		last = idx
	}

	// New 只装配：不得启动监听/拨号。
	newPart := src[strings.Index(src, "func New("):]
	newPart = newPart[:strings.Index(newPart, "func (s *Service) Run(")]
	for _, banned := range []string{"rt.Start(ctx)", "session.Dial("} {
		if strings.Contains(newPart, banned) {
			t.Fatalf("New 不应启动服务：发现 %q", banned)
		}
	}
}

// TestZServiceHandleServerWaitsBind：服务端有 bind 时，周期任务等设备登录后再放开。
func TestZServiceHandleServerWaitsBind(t *testing.T) {
	s := svc(ir.RoleServer, "cmd16")
	login := route("Login", ir.RoleClient, false, 0x01, 0x81)
	login.Bind = "device_mac"
	login.Kind = ir.KindHandle
	s.Routes = []ir.Route{login}
	p := &ir.Project{Module: "example.com/demo", Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}
	files := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": loginDesc()}}, p)
	src := files["internal/boot/echo_server/z_run.go"]
	if src == "" {
		t.Fatal("缺少 run.go")
	}

	body := src[strings.Index(src, "func (s *Service) Run("):]
	if strings.Contains(body, "rt.Scheduler().Resume()") {
		t.Fatal("服务端有 bind 时不应在 Run 里恢复调度（等第一台设备登录）")
	}
}

// loginDesc 是带登录消息的协议描述（bind 校验需要 LoginReq 存在）。
func loginDesc() *codec.ProtoDesc {
	return &codec.ProtoDesc{
		Package: "echo",
		Messages: map[string]*codec.Message{
			"LoginReq": {Name: "LoginReq", Fields: []codec.Field{{Name: "device_mac", Number: 1, Type: "STRING"}}},
			"LoginAns": {Name: "LoginAns", Fields: []codec.Field{{Name: "ok", Number: 1, Type: "BOOL"}}},
		},
	}
}

// TestZCustomCodecGenerated 锁定 custom 线格式的生成物：
// frame.go 适配器 + Blueprint 注入 + 骨架文件。
func TestZCustomCodecGenerated(t *testing.T) {
	s := svc(ir.RoleServer, "custom")
	s.Routes = []ir.Route{route("Ping", ir.RoleClient, false, 0x01, 0x81)}
	root := t.TempDir()
	s.Codec.Custom = filepath.Join(root, "proto", "echo", "dcps.go")
	p := &ir.Project{Module: "example.com/demo", Root: root, Services: []ir.Service{s}, Protos: []string{"/p/echo.proto"}}

	boot := emit(t, emitter.BootEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	frame := boot["internal/boot/echo_server/z_frame.go"]
	if frame == "" {
		t.Fatal("custom 应生成 frame.go")
	}
	assertParses(t, "frame.go", frame)
	for _, want := range []string{"func FrameWire() wire.CodecFactory"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("frame.go 缺少 %q:\n%s", want, frame)
		}
	}

	run := boot["internal/boot/echo_server/z_run.go"]
	for _, want := range []string{"FrameWire(),"} {
		if !strings.Contains(run, want) {
			t.Fatalf("run.go 缺少 %q:\n%s", want, run)
		}
	}
	assertParses(t, "run.go", run)

	// 骨架：首次生成铺一份能编译的实现（含 CRC32）。
	skel := emit(t, emitter.SkeletonEmitter{Descs: map[string]*codec.ProtoDesc{"echo": desc()}}, p)
	src := skel["proto/echo/dcps.go"]
	if src == "" {
		t.Fatal("应铺 custom 帧实现骨架")
	}
	assertParses(t, "dcps.go", src)
	for _, want := range []string{"func WireCodec() wire.CodecFactory", "func (codec) ReadFrame(", "crc32.ChecksumIEEE"} {
		if !strings.Contains(src, want) {
			t.Fatalf("骨架缺少 %q:\n%s", want, src)
		}
	}
}
