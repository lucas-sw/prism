# generate 模块梳理

`internal/generate` 是 **构建时编译器**：TOML / proto / SQL → 生成工程。

它不是运行时，不 import `pkg/net`、`pkg/session`、`pkg/assembly`、`pkg/httpproxy`。

## 一、入口

```text
cmd/prism/generate.go
  → generate.Run(root)
```

## 二、目录

```text
internal/generate/
├── pipeline.go         一次生成的编排
├── protoc.go           protoc 调用 + descriptor → codec.ProtoDesc
├── sink.go             落盘 / api.go 扫描 / 残留清理
│
├── ir/                 中间表示
│   ├── contract.go     TOML 原始结构
│   ├── model.go        Project / Service / Route / Task
│   ├── builder.go      TOML → IR
│   ├── validate.go     路由/模型/约束校验
│   ├── helpers.go      命名/解析小工具
│   ├── bindrule.go     绑定规则
│   └── bindcheck.go    绑定校验
│
├── codec/              线格式插件
│   ├── driver.go       Driver / Resolver / registry
│   ├── builtin.go      cmd16 / cmd32 注册
│   ├── custom.go       custom
│   └── tables.go       命令表
│
├── codegen/            GoFile 构造器
│   └── gofile.go
│
├── emitter/            纯内存发射器
│   ├── artifact.go     Emitter / Artifact / Policy / Header
│   ├── pb.go           命令号常量
│   ├── skeleton.go     业务骨架总入口
│   ├── skeleton_*.go   按产物拆的骨架
│   ├── facade.go       app
│   ├── boot.go         单服务 boot
│   ├── boot_bind.go    绑定注入
│   ├── boot_emit.go    codec/run 片段
│   ├── boot_entry.go   全进程入口
│   ├── boot_names.go   生成命名
│   ├── boot_run.go     生成 run.go
│   ├── bind_api.go     生成 api.go 绑定
│   └── model.go        生成物公共模型
│
└── sqlmodel/           SQL → 表模型
    └── sqlmodel.go
```

## 三、一次生成的顺序

```text
1. ir.ValidateBindRules
2. ir.Build
3. 每个 .proto 调一次 protoc：
      --go_out
      --descriptor_set_out
   → .pb.go + codec.ProtoDesc
4. codec.ResolveCmds
5. PbEmitter + SkeletonEmitter
6. 扫描 services/*/api.go（含本次内存 overlay）
7. FacadeEmitter + BootEmitter
8. Sink 落盘
9. pruneStale 清理旧生成物
```

## 四、关键接口

```go
type Emitter interface {
    Name() string
    Emit(p *ir.Project) ([]Artifact, error)
}

type Artifact struct {
    Path    string
    Content []byte
    Policy  Policy
}

const (
    Overwrite
    CreateIfMissing
)

type Driver interface {
    Name() string
    Validate(opts map[string]any, desc *ProtoDesc, routes []ir.Route) error
    Emit(g *codegen.GoFile, s ir.Service) error
}

type Resolver interface {
    ResolveCmds(opts map[string]any, desc *ProtoDesc, routes []ir.Route) ([]ir.Route, error)
}
```

## 五、输出归属

```text
internal/pb/<stem>/<stem>.pb.go    protoc 生成
internal/pb/<stem>/z_prism.go     PbEmitter
app/                      FacadeEmitter
app/boot/<svc>/                   BootEmitter
services/<svc>/...                SkeletonEmitter
```

策略：

```text
Overwrite       每次重写
CreateIfMissing 已存在则跳过
```

## 六、边界

```text
emitter 纯内存，不碰文件系统
protoc / sink / prune 才碰磁盘
ir 不回头解析 TOML
codec 不 import emitter
emitter 不 import pipeline
```

## 七、当前可继续优化的点

1. `scanFacades` 会修改 `proj.Facades`，与“Project 不可变”的注释冲突，可改成返回 `BuildResult`。
2. `Run` 直接 `fmt.Printf`，不利于测试；可返回 `Report` 或注入 logger。
3. `ir/builder.go` 已拆为 `builder/validate/helpers`。
4. `emitter/boot.go` 已拆为 `boot/boot_bind/boot_emit/boot_entry/boot_names`。
5. `pruneStale` 依赖文件头判断生成物，可改成显式 manifest。
