package generate

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/descriptorpb"

	"github.com/lucas-sw/prism/internal/generate/codec"
)

// compileProto 用一次 protoc 同时生成 .pb.go 与 descriptor，并转成驱动描述。
func compileProto(root, module, protoPath string) (*codec.ProtoDesc, error) {
	stem := stem(protoPath)
	out := filepath.Join(root, "internal", "pb", stem)
	if err := os.MkdirAll(out, 0o755); err != nil {
		return nil, err
	}
	descPath := filepath.Join(os.TempDir(), "prism-"+stem+".desc")
	defer os.Remove(descPath)

	args := []string{
		"-I", filepath.Dir(protoPath),
		"--go_out=" + out,
		"--go_opt=paths=source_relative",
		"--go_opt=M" + filepath.Base(protoPath) + "=" + module + "/internal/pb/" + stem + ";" + stem,
		"--descriptor_set_out=" + descPath,
		"--include_imports",
		protoPath,
	}
	if o, err := exec.Command("protoc", args...).CombinedOutput(); err != nil {
		return nil, fmt.Errorf("[pipeline:protoc] %s: %w\n%s", filepath.Base(protoPath), err, strings.TrimSpace(string(o)))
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
