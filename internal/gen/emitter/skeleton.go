package emitter

import (
	"fmt"
	"strings"

	"github.com/lucas-sw/prism/internal/gen/codec"
	"github.com/lucas-sw/prism/internal/gen/ir"
)

// SkeletonEmitter 生成 services/<svc>/ 的业务骨架。
//
// 所有产物策略均为 CreateIfMissing：已存在则一字节不动，
// 这是「手写代码永不被覆盖」的机制保证（而非约定）。
type SkeletonEmitter struct {
	// Descs 是协议名 → 描述（用于推导消息类型）。
	Descs map[string]*codec.ProtoDesc
}

// Name 实现 Emitter。
func (SkeletonEmitter) Name() string { return "skeleton" }

// descFor 返回该服务的协议描述。
func (e SkeletonEmitter) descFor(svc ir.Service) *codec.ProtoDesc {
	if e.Descs == nil {
		return nil
	}
	return e.Descs[protoStem(svc.Proto)]
}

// Emit 实现 Emitter。
func (e SkeletonEmitter) Emit(p *ir.Project) ([]Artifact, error) {
	var out []Artifact
	for _, svc := range sortedService(p) {
		files, err := e.emitServiceTree(p, svc)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", svc.Name, err)
		}
		out = append(out, files...)
	}
	return out, nil
}

// apiPolicy 决定 api.go 的落盘策略。
//
// 有 public 路由时它是纯生成物（public 方法随契约变），每次覆盖；
// 否则交给业务手写，只在缺失时生成骨架。
func apiPolicy(svc ir.Service) Policy {
	if len(svc.PublicRoutes()) > 0 {
		return Overwrite
	}
	return CreateIfMissing
}

// emitServiceTree 生成一个服务的四层骨架。
func (e SkeletonEmitter) emitServiceTree(p *ir.Project, svc ir.Service) ([]Artifact, error) {
	dir := "services/" + svc.Name

	store, err := e.emitStorePkg(p, svc)
	if err != nil {
		return nil, err
	}
	reqctx, err := emitReqCtx(p, svc)
	if err != nil {
		return nil, err
	}
	api, err := e.emitAPI(p, svc)
	if err != nil {
		return nil, err
	}
	hFiles, err := e.emitHandlerPkg(p, svc)
	if err != nil {
		return nil, err
	}

	out := []Artifact{
		{Path: dir + "/store/store.go", Content: store, Policy: CreateIfMissing},
		{Path: dir + "/reqctx/reqctx.go", Content: reqctx, Policy: Overwrite},
		{Path: dir + "/api.go", Content: api, Policy: apiPolicy(svc)},
	}
	out = append(out, hFiles...)
	return out, nil
}

// prefixComma 把参数列表拼成 ", a, b" 形式（为空时返回空串）。
func prefixComma(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return ", " + strings.Join(args, ", ")
}

// echoPair 是请求字段 → 响应同名字段。
type echoPair struct{ req, resp string }
