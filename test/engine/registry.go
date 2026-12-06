package engine

import "sort"

// Registry 保存已注册的协议适配器。
// 由具体项目在自己的包里实现 Adapter 并注册，引擎不 import 任何生成包。
var registry = map[string]Adapter{}

// Register 注册一个适配器；由项目的 init() 或 main() 调用。
func Register(a Adapter) { registry[a.Name()] = a }

// Adapters 返回全部已注册的适配器，按名称排序。
func Adapters() []Adapter {
	out := make([]Adapter, 0, len(registry))
	for _, a := range registry {
		out = append(out, a)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out
}

// Get 按名称取适配器。
func Get(name string) (Adapter, bool) {
	a, ok := registry[name]
	return a, ok
}
