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

	// ④ 扫描 services/*/api.go，得到对外接口。
	facades, err := scanFacades(root, proj.Services)
	if err != nil {
		return err
	}
	proj.Facades = facades

	// ⑤ 发射（纯内存）。
	files, err := p.emit(proj)
	if err != nil {
		return err
	}

	// ⑥ 落盘。
	if err := sink(root, files); err != nil {
		return err
	}

	// ⑦ 命令号常量汇总到 gen/pb（services 与 boot 共用）。
	if err := emitPBCommands(root, proj); err != nil {
		return err
	}

	// ⑧ 清理不再产出的生成物（切换 codec 后遗留的文件）。
	if err := pruneStale(root, proj, files); err != nil {
		return err
	}

	fmt.Printf("✓ 生成完成：%d 个协议、%d 个服务\n", len(proj.Protos), len(proj.Services))
	return nil
}

// emit 依次运行全部发射器。
func (p *Pipeline) emit(proj *ir.Project) ([]emitter.Artifact, error) {
	descs := p.Descs
	all := []emitter.Emitter{
		emitter.PbEmitter{},
		emitter.FacadeEmitter{},
		emitter.BootEmitter{Descs: descs},
		emitter.SkeletonEmitter{Descs: descs},
	}
	var out []emitter.Artifact
	for _, e := range all {
		files, err := e.Emit(proj)
		if err != nil {
			return nil, fmt.Errorf("[emit:%s] %w", e.Name(), err)
		}
		out = append(out, files...)
	}
	return out, nil
}

// resolveCmds 让驱动回填命令号。
func (p *Pipeline) resolveCmds(proj *ir.Project) error {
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
			svc.Routes = routes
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
