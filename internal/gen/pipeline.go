package gen

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/emitter"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// Pipeline 编排一次完整生成：IR → Emitters → []Artifact → Sink。
//
// 这是唯一做磁盘 I/O 的地方（Sink），Emitter 全部是纯内存函数。
type Pipeline struct {
	Root  string
	Descs map[string]*codec.ProtoDesc
}

// Run 执行一次生成。
func Run(root string) error {
	p := &Pipeline{Root: root, Descs: map[string]*codec.ProtoDesc{}}

	// ① 归一化：所有关键字语义在 ir.Build 一次算完。
	//
	// 先自检防呆规则表：表写错（规则名与正则不配对）属于生成器缺陷，
	// 必须在产出任何代码之前暴露，而不是让生成物编译失败。
	if err := ir.ValidateBindRules(); err != nil {
		return err
	}
	proj, err := ir.Build(root)
	if err != nil {
		return err
	}

	// ② 编译 .proto（唯一需要外部进程的步骤，同源去重）。
	for _, protoPath := range proj.Protos {
		if err := emitter.CompileProto(root, proj.Module, protoPath); err != nil {
			return err
		}
		desc, err := compileDesc(protoPath)
		if err != nil {
			return err
		}
		p.Descs[stem(protoPath)] = desc
	}

	// ③ 驱动回填命令号（envelope 的 oneof 分支字段号即命令号）。
	if err := p.resolveCmds(proj); err != nil {
		return err
	}

	// ④ 先发射 pb 与骨架：骨架产出的 services/*/api.go 是门面扫描的输入。
	var files []emitter.Artifact
	for _, e := range []emitter.Emitter{emitter.PbEmitter{}, emitter.SkeletonEmitter{Descs: p.Descs}} {
		got, err := p.emitOne(proj, e)
		if err != nil {
			return err
		}
		files = append(files, got...)
	}

	// ⑤ 扫描 services/*/api.go，得到对外接口。
	//
	// api.go 若是「生成物」（有 public 路由时每次覆盖），必须用本次内存里的内容：
	//   - 首次生成时它还不在磁盘上；
	//   - 已存在时磁盘上是上一次的内容（少一个 public 方法就少一个门面接口），
	//     用它扫描会让 app.<Service> 永远慢一拍。
	// 只有「手写 api.go」（无 public 路由）才以磁盘为准。
	overlay := map[string][]byte{}
	for _, a := range files {
		if strings.HasSuffix(a.Path, "/api.go") && a.Policy == emitter.Overwrite {
			overlay[a.Path] = a.Content
		}
	}
	facades, err := scanFacades(root, proj.Services, overlay)
	if err != nil {
		return err
	}
	proj.Facades = facades

	// ⑥ 发射依赖门面的产物（gen/p 与 gen/boot），一起落盘。
	for _, e := range []emitter.Emitter{emitter.FacadeEmitter{}, emitter.BootEmitter{Descs: p.Descs}} {
		got, err := p.emitOne(proj, e)
		if err != nil {
			return err
		}
		files = append(files, got...)
	}

	// ⑥ 落盘。
	if err := sink(root, files); err != nil {
		return err
	}

	// ⑧ 清理不再产出的生成物（切换 codec 后遗留的文件）。
	if err := pruneStale(root, proj, files); err != nil {
		return err
	}

	fmt.Printf("✓ 生成完成：%d 个协议、%d 个服务\n", len(proj.Protos), len(proj.Services))
	return nil
}

// emitOne 运行单个发射器，错误带上发射器名。
func (p *Pipeline) emitOne(proj *ir.Project, e emitter.Emitter) ([]emitter.Artifact, error) {
	files, err := e.Emit(proj)
	if err != nil {
		return nil, fmt.Errorf("[emit:%s] %w", e.Name(), err)
	}
	return files, nil
}

// resolveCmds 让驱动回填命令号。
func (p *Pipeline) resolveCmds(proj *ir.Project) error {
	// 命令号常量按「协议分组」生成：同一份 .proto 下的服务必须共用一种 codec，
	// 否则同一个消息会推导出两个命令号，后写的会静默覆盖前面的常量。
	groupCodec := map[string]string{}
	for _, svc := range proj.Services {
		g := stem(svc.Proto)
		if prev, ok := groupCodec[g]; ok && prev != svc.Codec.Type {
			return fmt.Errorf("[codec] 协议分组 %q 同时被 %s 与 %s 以不同线格式使用 -> Hint: 把两种线格式拆成两个 .proto 分组",
				g, prev, svc.Codec.Type)
		}
		groupCodec[g] = svc.Codec.Type
	}
	for i := range proj.Services {
		svc := &proj.Services[i]
		d, err := codec.Lookup(svc.Codec.Type)
		if err != nil {
			return err
		}
		desc := p.Descs[stem(svc.Proto)]
		if desc == nil {
			return fmt.Errorf("[pipeline] %s 缺少协议描述", svc.Name)
		}
		if err := d.Validate(svc.Codec.Options, desc, svc.Routes); err != nil {
			return fmt.Errorf("[codec] %s: %w", svc.Name, err)
		}
		if r, ok := d.(codec.Resolver); ok {
			routes, err := r.ResolveCmds(svc.Codec.Options, desc, svc.Routes)
			if err != nil {
				return fmt.Errorf("[codec] %s: %w", svc.Name, err)
			}
			// 驱动回填与显式声明不一致时必须报错：曾出现 envelope 模式写
			// req_cmd = 0x01、实际按 oneof 字段号 0x02 生成且无任何提示。
			for i := range svc.Routes {
				old, got := svc.Routes[i], routes[i]
				if old.HasCmd && got.Cmd != old.Cmd {
					return fmt.Errorf("[codec] %s: 路由 %s 声明 req_cmd = 0x%02X，但 %s 模式按契约推导为 0x%02X -> Hint: 该模式请删除 req_cmd",
						svc.Name, old.Name, old.Cmd, d.Name(), got.Cmd)
				}
				if old.HasResp && got.RespCmd != old.RespCmd {
					return fmt.Errorf("[codec] %s: 路由 %s 声明 resp_cmd = 0x%02X，但 %s 模式按契约推导为 0x%02X -> Hint: 该模式请删除 resp_cmd",
						svc.Name, old.Name, old.RespCmd, d.Name(), got.RespCmd)
				}
			}
			svc.Routes = routes
		}
		// 驱动回填之后再校验命令号完整性：envelope 的 resp_cmd 来自 oneof。
		for i, rt := range svc.Routes {
			if rt.Resp != "" && !rt.HasResp {
				return fmt.Errorf("[codec] %s: 第 %d 条(%s) 声明了 resp = %q 但没有 resp_cmd -> Hint: 该线格式需要显式 resp_cmd",
					svc.Name, i+1, rt.Name, rt.Resp)
			}
			if rt.Req != "" && !rt.HasCmd {
				return fmt.Errorf("[codec] %s: 第 %d 条(%s) 缺少 req_cmd", svc.Name, i+1, rt.Name)
			}
		}
	}
	return nil
}

// compileDesc 编译一个 .proto 并转换成驱动可见的描述。
func compileDesc(protoPath string) (*codec.ProtoDesc, error) {
	descPath := filepath.Join(os.TempDir(), "prism-"+stem(protoPath)+".desc")
	defer os.Remove(descPath)

	if err := runProtoc(protoPath, descPath); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(descPath)
	if err != nil {
		return nil, err
	}
	fds := &descriptorpb.FileDescriptorSet{}
	if err := proto.Unmarshal(data, fds); err != nil {
		return nil, fmt.Errorf("[pipeline] 解析 %s 失败: %w", filepath.Base(protoPath), err)
	}
	return toDesc(fds), nil
}

// toDesc 把 FileDescriptorSet 转成 codec.ProtoDesc。
func toDesc(fds *descriptorpb.FileDescriptorSet) *codec.ProtoDesc {
	out := &codec.ProtoDesc{Messages: map[string]*codec.Message{}}
	for _, f := range fds.GetFile() {
		if out.Package == "" && len(f.GetMessageType()) > 0 {
			out.Package = f.GetPackage()
		}
		for _, m := range f.GetMessageType() {
			msg := &codec.Message{Name: m.GetName(), Oneofs: map[string][]string{}}
			for _, fld := range m.GetField() {
				field := codec.Field{
					Name:     fld.GetName(),
					Number:   fld.GetNumber(),
					Type:     strings.TrimPrefix(fld.GetType().String(), "TYPE_"),
					TypeName: fld.GetTypeName(),
					Repeated: fld.GetLabel() == descriptorpb.FieldDescriptorProto_LABEL_REPEATED,
				}
				if fld.OneofIndex != nil {
					idx := int(fld.GetOneofIndex())
					if idx < len(m.GetOneofDecl()) {
						field.Oneof = m.GetOneofDecl()[idx].GetName()
						msg.Oneofs[field.Oneof] = append(msg.Oneofs[field.Oneof], fld.GetName())
					}
				}
				msg.Fields = append(msg.Fields, field)
			}
			out.Messages[m.GetName()] = msg
		}
	}
	return out
}

// stem 返回协议文件名（不含扩展名）。
func stem(protoPath string) string {
	base := filepath.Base(protoPath)
	return strings.TrimSuffix(base, ".proto")
}

// sortedArtifacts 按路径排序，保证写入顺序稳定。
func sortedArtifacts(files []emitter.Artifact) []emitter.Artifact {
	out := append([]emitter.Artifact(nil), files...)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
