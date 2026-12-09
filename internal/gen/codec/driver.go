// Package codec 是编解码插件层：所有线格式差异都收口在 CodecDriver 里。
//
// 新增线格式不需要动 BootEmitter，只需实现本接口并注册。
package codec

import (
	"fmt"
	"sort"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codegen"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// Driver 是一种线格式的编解码插件。
type Driver interface {
	// Name 是驱动名（契约里 codec 的取值）。
	Name() string
	// Validate 校验 [codec] 参数与协议、路由是否自洽。
	Validate(opts map[string]any, desc *ProtoDesc, routes []ir.Route) error
	// Emit 在 boot 包里生成该线格式所需的代码（命令表、配对表、codec 装配）。
	Emit(g *codegen.GoFile, s ir.Service) error
}

// ProtoDesc 是驱动可见的协议描述（消息与字段），与 protobuf 解耦。
type ProtoDesc struct {
	Package  string
	Messages map[string]*Message
}

// Message 是一条消息的描述。
type Message struct {
	Name   string
	Fields []Field
	Oneofs map[string][]string
}

// Field 是一个字段。
type Field struct {
	Name     string
	Number   int32
	Type     string
	TypeName string
	Oneof    string
	Repeated bool
}

// Field 按名字查找字段。
func (m *Message) Field(name string) (Field, bool) {
	for _, f := range m.Fields {
		if f.Name == name {
			return f, true
		}
	}
	// 契约里习惯写 snake_case（terminal_id），proto 里可能是 camelCase（terminalId）：
	// 两边都归一化后再比，避免「看起来有却找不到」。
	want := snakeIdent(name)
	for _, f := range m.Fields {
		if snakeIdent(f.Name) == want {
			return f, true
		}
	}
	return Field{}, false
}

// snakeIdent 把 camelCase / kebab-case 归一成 snake_case（只用于字段名比较）。
func snakeIdent(s string) string {
	var b strings.Builder
	rs := []rune(s)
	for i, r := range rs {
		if r == '-' || r == ' ' {
			r = '_'
		}
		if r >= 'A' && r <= 'Z' {
			prevLower := i > 0 && rs[i-1] >= 'a' && rs[i-1] <= 'z'
			nextLower := i+1 < len(rs) && rs[i+1] >= 'a' && rs[i+1] <= 'z'
			if i > 0 && (prevLower || (!nextLower && rs[i-1] >= 'A' && rs[i-1] <= 'Z')) {
				b.WriteByte('_')
			}
			r += 'a' - 'A'
		}
		b.WriteRune(r)
	}
	return b.String()
}

// registry 是内置驱动注册表。
var registry = map[string]Driver{}

func register(d Driver) { registry[d.Name()] = d }

// Names 返回全部已注册驱动名（有序）。
func Names() []string {
	out := make([]string, 0, len(registry))
	for k := range registry {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Lookup 按名字取驱动。
func Lookup(name string) (Driver, error) {
	d, ok := registry[name]
	if !ok {
		return nil, fmt.Errorf("[codec] 未知编解码器 %q -> Hint: 内置驱动为 %v", name, Names())
	}
	return d, nil
}

// Resolver 是可选扩展：命令号不在契约里写明（如 envelope 的 oneof 分支）时，
// 由驱动回填真实命令号。
type Resolver interface {
	ResolveCmds(opts map[string]any, desc *ProtoDesc, routes []ir.Route) ([]ir.Route, error)
}
