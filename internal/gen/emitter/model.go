package emitter

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/lucas-sw/prism/internal/gen/ir"
	"github.com/lucas-sw/prism/internal/gen/sqlmodel"
)

// 本文件生成 services/<svc>/model：把 .sql 里的表变成带方法的 struct。
//
// 方法风格对齐 warn/internal/model：Create / Get / Modify / Remove，
// 外加 Query<Type>() 构建列表查询。db 不传参——model 直接用
// store.Store().DB()（store 在装配层 Init 一次，取不到即 panic）。
//
// 只依赖 pkg/db，不引入 gorm。

// emitModelPkg 生成 model 包的全部文件。
func emitModelPkg(p *ir.Project, svc ir.Service, tables []sqlmodel.Table) ([]Artifact, error) {
	if len(tables) == 0 {
		return nil, nil
	}
	dir := "services/" + svc.Name + "/model"

	var out []Artifact
	for _, t := range tables {
		src, err := emitModelFile(p, svc, t)
		if err != nil {
			return nil, fmt.Errorf("model/%s: %w", t.Name, err)
		}
		out = append(out, Artifact{Path: dir + "/" + strings.ToLower(t.Name) + ".go", Content: src, Policy: CreateIfMissing})
	}
	if len(tables) > 0 {
		migrations, err := emitCatalog(p, svc, tables)
		if err != nil {
			return nil, err
		}
		out = append(out, migrations)
	}
	query, err := emitQueryFile(p, svc, tables)
	if err != nil {
		return nil, err
	}
	out = append(out, Artifact{Path: dir + "/query.go", Content: query, Policy: Overwrite})
	return out, nil
}

// modelType 表名 → 导出类型名：ota_task → OtaTask。
func modelType(table string) string {
	var b strings.Builder
	up := true
	for _, r := range table {
		if r == '_' || r == '-' {
			up = true
			continue
		}
		if up {
			b.WriteRune(unicode.ToUpper(r))
			up = false
			continue
		}
		b.WriteRune(r)
	}
	name := b.String()
	if name == "" || (name[0] >= '0' && name[0] <= '9') {
		name = "T" + name
	}
	return name
}

// fieldName 列名 → 导出字段名：terminal_id → TerminalId。
func fieldName(col string) string { return modelType(col) }

// emitModelFile 生成单表文件。
func emitModelFile(p *ir.Project, svc ir.Service, t sqlmodel.Table) ([]byte, error) {
	g := goFile("model")

	typ := modelType(t.Name)
	storePkg := g.Use(svc.Pkg(p.Module) + "/store")
	dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
	g.Use("context")
	g.Use("fmt")
	g.Use("sort")
	g.Use("strings")
	g.Use("database/sql")

	// ── struct ──
	g.L("// %s 对应表 %s。%s", typ, t.Name, t.Comment)
	g.L("type %s struct {", typ)
	for _, c := range t.Columns {
		tag := fmt.Sprintf(`col:"%s"`, c.Name)
		if c.Name == t.PK {
			tag += ` primary_key:"true"`
		}
		g.L("\t%s %s `%s` // %s", fieldName(c.Name), c.GoType, tag, c.Comment)
	}
	g.L("}")
	g.L("")
	g.L("// TableName 返回表名。")
	g.L("func (%s) TableName() string { return %q }", typ, t.Name)
	g.L("")

	pk := t.PK
	pkField := fieldName(pk)
	pkType := fieldType(t, pk)

	// ── Create ──
	g.L("// Create 插入一行；自增主键由数据库生成。")
	g.L("func (row *%s) Create() error {", typ)
	g.L("\tvar names []string")
	g.L("\tvar marks []string")
	g.L("\tvar args []any")
	for _, c := range t.Columns {
		if c.AutoInc {
			continue
		}
		g.L("\tnames = append(names, %q)", c.Name)
		g.L("\tmarks = append(marks, \"?\")")
		g.L("\targs = append(args, row.%s)", fieldName(c.Name))
	}
	g.L("\tq := fmt.Sprintf(\"INSERT INTO "+t.Name+" (%%s) VALUES (%%s)\", strings.Join(names, %q), strings.Join(marks, %q))", ", ", ", ")
	if pk != "" && hasAutoInc(t) {
		g.L("\tres, err := %s.Store().DB().ExecContext(context.Background(), q, args...)", storePkg)
	} else {
		g.L("\t_, err := %s.Store().DB().ExecContext(context.Background(), q, args...)", storePkg)
	}
	if pk != "" && hasAutoInc(t) {
		g.L("\tif err == nil {")
		g.L("\t\tif id, idErr := res.LastInsertId(); idErr == nil {")
		g.L("\t\t\trow.%s = %s(id)", pkField, pkType)
		g.L("\t\t}")
		g.L("\t}")
	}
	g.L("\treturn err")
	g.L("}")
	g.L("")

	// ── Get ──
	g.L("// Get 按主键查一行；不存在时返回 (nil, nil)。")
	g.L("func (row *%s) Get() (*%s, error) {", typ, typ)
	if pk == "" {
		g.L("\treturn nil, fmt.Errorf(%q)", "table "+t.Name+" has no primary key")
	} else {
		g.L("\tq := fmt.Sprintf(\"SELECT %%s FROM %%s WHERE %%s = ?\", %q, %q, %q)", selectCols(t), t.Name, pk)
		g.L("\tout := &%s{}", typ)
		g.L("\terr := %s.Store().DB().QueryRowContext(context.Background(), q, row.%s).Scan(%s)", storePkg, pkField, scanArgs(t, "out"))
		g.L("\tif err == sql.ErrNoRows {")
		g.L("\t\treturn nil, nil")
		g.L("\t}")
		g.L("\treturn out, err")
	}
	g.L("}")
	g.L("")

	// ── Modify ──
	g.L("// Modify 按主键更新给定字段（列名 → 新值）。")
	g.L("func (row *%s) Modify(update map[string]any) error {", typ)
	if pk == "" {
		g.L("\treturn fmt.Errorf(%q)", "table "+t.Name+" has no primary key")
	} else {
		g.L("\tif row.%s == %s {", pkField, zeroOf(pkType))
		g.L("\t\treturn fmt.Errorf(%q)", "empty primary key in "+typ)
		g.L("\t}")
		g.L("\tif len(update) == 0 {")
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\tsets := make([]string, 0, len(update))")
		g.L("\targs := make([]any, 0, len(update)+1)")
		g.L("\tfor col, v := range update {")
		g.L("\t\tsets = append(sets, col+\" = ?\")")
		g.L("\t\targs = append(args, v)")
		g.L("\t}")
		g.L("\tsort.Strings(sets)")
		g.L("\tqs := fmt.Sprintf(\"UPDATE "+t.Name+" SET %%s WHERE "+pk+" = ?\", strings.Join(sets, %q))", ", ")
		g.L("\targs = append(args, row.%s)", pkField)
		g.L("\t_, err := %s.Store().DB().ExecContext(context.Background(), qs, args...)", storePkg)
		g.L("\treturn err")
	}
	g.L("}")
	g.L("")

	// ── Remove ──
	g.L("// Remove 按主键删除。")
	g.L("func (row *%s) Remove() error {", typ)
	if pk == "" {
		g.L("\treturn fmt.Errorf(%q)", "table "+t.Name+" has no primary key")
	} else {
		g.L("\tif row.%s == %s {", pkField, zeroOf(pkType))
		g.L("\t\treturn nil")
		g.L("\t}")
		g.L("\t_, err := %s.Store().DB().ExecContext(context.Background(), %q, row.%s)",
			storePkg, "DELETE FROM "+t.Name+" WHERE "+pk+" = ?", pkField)
		g.L("\treturn err")
	}
	g.L("}")
	g.L("")

	// ── 列构造器 ──
	g.L("// %sCol 是本表的列构造器，如 %sCol.TerminalId.Eq(7)。", typ, typ)
	g.L("var %sCol = struct {", typ)
	for _, c := range t.Columns {
		g.L("\t%s %s", fieldName(c.Name), colType(c.GoType))
	}
	g.L("}{")
	for _, c := range t.Columns {
		g.L("\t%s: %s{Name: %q},", fieldName(c.Name), colType(c.GoType), c.Name)
	}
	g.L("}")
	g.L("")

	// ── 查询构造器 ──
	g.L("// Query%s 构造一次查询。", typ)
	g.L("func Query%s() *%sQuery {", typ, typ)
	g.L("\treturn &%sQuery{q: %s.NewQuery(%q, %q)}", typ, dbPkg, t.Name, selectCols(t))
	g.L("}")
	g.L("")
	g.L("// %sQuery 是 %s 的查询构造器。", typ, t.Name)
	g.L("type %sQuery struct {", typ)
	g.L("\tq *%s.Query", dbPkg)
	g.L("}")
	g.L("")
	g.L("// Where 追加条件。")
	g.L("func (x *%sQuery) Where(exprs ...%s.Expr) *%sQuery {", typ, dbPkg, typ)
	g.L("\tx.q = x.q.Where(exprs...)")
	g.L("\treturn x")
	g.L("}")
	g.L("")
	g.L("// Order 追加排序；不传时按主键倒序。")
	g.L("func (x *%sQuery) Order(orders ...%s.Order) *%sQuery {", typ, dbPkg, typ)
	g.L("\tx.q = x.q.Order(orders...)")
	g.L("\treturn x")
	g.L("}")
	g.L("")
	g.L("// Limit 设置条数与偏移；n <= 0 表示不限。")
	g.L("func (x *%sQuery) Limit(n, offset int) *%sQuery {", typ, typ)
	g.L("\tx.q = x.q.Limit(n, offset)")
	g.L("\treturn x")
	g.L("}")
	g.L("")
	g.L("// Find 执行查询，返回列表与总数。")
	g.L("func (x *%sQuery) Find() ([]*%s, int64, error) {", typ, typ)
	g.L("\treturn FindQuery(x.q, scan%s)", typ)
	g.L("}")
	g.L("")
	g.L("// scan%s 把一行扫进结构体。", typ)
	g.L("func scan%s(rows *sql.Rows) (*%s, error) {", typ, typ)
	g.L("\tout := &%s{}", typ)
	g.L("\tif err := rows.Scan(%s); err != nil {", scanArgs(t, "out"))
	g.L("\t\treturn nil, err")
	g.L("\t}")
	g.L("\treturn out, nil")
	g.L("}")

	return g.Bytes()
}

// scanArgs 生成 "&out.A, &out.B, ..."。
func scanArgs(t sqlmodel.Table, varName string) string {
	var fields []string
	for _, c := range t.Columns {
		fields = append(fields, "&"+varName+"."+fieldName(c.Name))
	}
	return strings.Join(fields, ", ")
}

// selectCols 返回 SELECT 的列清单。
func selectCols(t sqlmodel.Table) string {
	var cols []string
	for _, c := range t.Columns {
		cols = append(cols, c.Name)
	}
	return strings.Join(cols, ", ")
}

// hasAutoInc 报告表是否有自增主键。
func hasAutoInc(t sqlmodel.Table) bool {
	for _, c := range t.Columns {
		if c.AutoInc {
			return true
		}
	}
	return false
}

// fieldType 返回某列的 Go 类型；列不存在时返回 "string"。
func fieldType(t sqlmodel.Table, col string) string {
	for _, c := range t.Columns {
		if c.Name == col {
			return c.GoType
		}
	}
	return "string"
}

// colType 返回该 Go 类型对应的列构造器类型。
func colType(goType string) string {
	switch goType {
	case "int32", "int64":
		return "db.Int64Col"
	case "uint32", "uint64", "int":
		return "db.Int64Col"
	case "float64", "float32":
		return "db.Float64Col"
	case "bool":
		return "db.BoolCol"
	case "[]byte":
		return "db.BytesCol"
	}
	return "db.StringCol"
}

// zeroOf 返回该类型的主键零值字面量。
func zeroOf(goType string) string {
	switch goType {
	case "[]byte":
		return "nil"
	case "string":
		return `""`
	case "bool":
		return "false"
	}
	return "0"
}

// emitQueryFile 生成 model/query.go：包级辅助。
func emitQueryFile(p *ir.Project, svc ir.Service, tables []sqlmodel.Table) ([]byte, error) {
	g := goFile("model")
	dbPkg := g.Use("github.com/lucas-sw/prism/pkg/db")
	storePkg := g.Use(svc.Pkg(p.Module) + "/store")
	g.Use("context")
	g.Use("database/sql")

	g.L("// Package model 是服务 %s 的数据表模型（由 .sql 生成）。", svc.Name)
	g.L("//")
	g.L("// 每个表一个文件，方法：Create / Get / Modify / Remove，")
	g.L("// 列表查询用 Query<Type>() 构建。")
	g.L("//")
	g.L("// db 不传参：直接用 store.Store().DB()（装配层 Init 一次，取不到即 panic）。")
	g.L("")
	g.L("// Tables 返回本服务管理的全部表名。")
	g.L("func Tables() []string {")
	g.L("\treturn []string{")
	for _, t := range tables {
		g.L("\t\t%q,", t.Name)
	}
	g.L("\t}")
	g.L("}")
	g.L("")
	g.L("// NewQuery 构造一次查询。")
	g.L("func NewQuery(table, cols string) *%s.Query {", dbPkg)
	g.L("\treturn %s.NewQuery(table, cols)", dbPkg)
	g.L("}")
	g.L("")
	g.L("// FindQuery 执行查询并把每行交给 scan。")
	g.L("func FindQuery[T any](q *%s.Query, scan func(*sql.Rows) (*T, error)) ([]*T, int64, error) {", dbPkg)
	g.L("\tctx := %s.WithContext(context.Background(), %s.Store().DB())", dbPkg, storePkg)
	g.L("\treturn %s.FindContext(ctx, q, scan)", dbPkg)
	g.L("}")
	return g.Bytes()
}

// emitCatalog 生成 model/migrations：内嵌 SQLite DDL。
//
// 单独成包是为了打破依赖环：store 需要它建表，model 需要 store 取连接。
func emitCatalog(p *ir.Project, svc ir.Service, tables []sqlmodel.Table) (Artifact, error) {
	g := goFile("migrations")
	g.Use("io")
	g.Use("io/fs")
	g.Use("sort")
	g.Use("time")

	g.L("// Migrations 返回建表 DDL（SQLite 方言，由 .sql 结构转写）。")
	g.L("//")
	g.L("// 装配层执行：db.Migrate(ctx, model.Migrations())。")
	g.L("func Migrations() fs.FS { return migrationFS{} }")
	g.L("")
	g.L("// migrationFiles 是文件名 → 建表 DDL。")
	g.L("var migrationFiles = map[string]string{")
	for _, t := range tables {
		g.L("\t%q: %q,", t.Name+".sql", sqliteDDL(t))
	}
	g.L("}")
	g.L("")
	g.L("// migrationFS 是只读的 DDL 集合。")
	g.L("type migrationFS struct{}")
	g.L("")
	g.L("// Stat 让 fs.WalkDir 能识别根目录。")
	g.L("func (migrationFS) Stat(name string) (fs.FileInfo, error) {")
	g.L("\tif name == \".\" || name == \"\" {")
	g.L("\t\treturn dirInfo{name: \".\"}, nil")
	g.L("\t}")
	g.L("\tif _, ok := migrationFiles[name]; !ok {")
	g.L("\t\treturn nil, &fs.PathError{Op: \"stat\", Path: name, Err: fs.ErrNotExist}")
	g.L("\t}")
	g.L("\treturn fileInfo{name: name, size: int64(len(migrationFiles[name]))}, nil")
	g.L("}")
	g.L("")
	g.L("// dirInfo 代表根目录。")
	g.L("type dirInfo struct{ name string }")
	g.L("")
	g.L("// Name 实现 fs.FileInfo。")
	g.L("func (d dirInfo) Name() string { return d.name }")
	g.L("")
	g.L("// Size 实现 fs.FileInfo。")
	g.L("func (dirInfo) Size() int64 { return 0 }")
	g.L("")
	g.L("// Mode 实现 fs.FileInfo。")
	g.L("func (dirInfo) Mode() fs.FileMode { return fs.ModeDir | 0o555 }")
	g.L("")
	g.L("// ModTime 实现 fs.FileInfo。")
	g.L("func (dirInfo) ModTime() time.Time { return time.Time{} }")
	g.L("")
	g.L("// IsDir 实现 fs.FileInfo。")
	g.L("func (dirInfo) IsDir() bool { return true }")
	g.L("")
	g.L("// Sys 实现 fs.FileInfo。")
	g.L("func (dirInfo) Sys() any { return nil }")
	g.L("")
	g.L("// Open 实现 fs.FS。")
	g.L("func (migrationFS) Open(name string) (fs.File, error) {")
	g.L("\tbody, ok := migrationFiles[name]")
	g.L("\tif !ok {")
	g.L("\t\treturn nil, &fs.PathError{Op: \"open\", Path: name, Err: fs.ErrNotExist}")
	g.L("\t}")
	g.L("\treturn &migrationFile{name: name, body: []byte(body)}, nil")
	g.L("}")
	g.L("")
	g.L("// ReadFile 实现 fs.ReadFileFS。")
	g.L("func (migrationFS) ReadFile(name string) ([]byte, error) {")
	g.L("\tbody, ok := migrationFiles[name]")
	g.L("\tif !ok {")
	g.L("\t\treturn nil, &fs.PathError{Op: \"read\", Path: name, Err: fs.ErrNotExist}")
	g.L("\t}")
	g.L("\treturn []byte(body), nil")
	g.L("}")
	g.L("")
	g.L("// ReadDir 实现 fs.ReadDirFS。")
	g.L("func (migrationFS) ReadDir(dir string) ([]fs.DirEntry, error) {")
	g.L("\tif dir != \".\" && dir != \"\" {")
	g.L("\t\treturn nil, &fs.PathError{Op: \"readdir\", Path: dir, Err: fs.ErrNotExist}")
	g.L("\t}")
	g.L("\tnames := make([]string, 0, len(migrationFiles))")
	g.L("\tfor n := range migrationFiles {")
	g.L("\t\tnames = append(names, n)")
	g.L("\t}")
	g.L("\tsort.Strings(names)")
	g.L("\tentries := make([]fs.DirEntry, 0, len(names))")
	g.L("\tfor _, n := range names {")
	g.L("\t\tentries = append(entries, dirEntry(n))")
	g.L("\t}")
	g.L("\treturn entries, nil")
	g.L("}")
	g.L("")
	g.L("// migrationFile 是内存中的 DDL 文件。")
	g.L("type migrationFile struct {")
	g.L("\tname string")
	g.L("\tbody []byte")
	g.L("\toff  int")
	g.L("}")
	g.L("")
	g.L("// Stat 实现 fs.File。")
	g.L("func (f *migrationFile) Stat() (fs.FileInfo, error) {")
	g.L("\treturn fileInfo{name: f.name, size: int64(len(f.body))}, nil")
	g.L("}")
	g.L("")
	g.L("// Read 实现 fs.File。")
	g.L("func (f *migrationFile) Read(p []byte) (int, error) {")
	g.L("\tif f.off >= len(f.body) {")
	g.L("\t\treturn 0, io.EOF")
	g.L("\t}")
	g.L("\tn := copy(p, f.body[f.off:])")
	g.L("\tf.off += n")
	g.L("\treturn n, nil")
	g.L("}")
	g.L("")
	g.L("// Close 实现 fs.File。")
	g.L("func (*migrationFile) Close() error { return nil }")
	g.L("")
	g.L("// fileInfo 是内存文件的元数据。")
	g.L("type fileInfo struct {")
	g.L("\tname string")
	g.L("\tsize int64")
	g.L("}")
	g.L("")
	g.L("// Name 实现 fs.FileInfo。")
	g.L("func (i fileInfo) Name() string { return i.name }")
	g.L("")
	g.L("// Size 实现 fs.FileInfo。")
	g.L("func (i fileInfo) Size() int64 { return i.size }")
	g.L("")
	g.L("// Mode 实现 fs.FileInfo。")
	g.L("func (i fileInfo) Mode() fs.FileMode { return 0o444 }")
	g.L("")
	g.L("// ModTime 实现 fs.FileInfo。")
	g.L("func (i fileInfo) ModTime() time.Time { return time.Time{} }")
	g.L("")
	g.L("// IsDir 实现 fs.FileInfo。")
	g.L("func (i fileInfo) IsDir() bool { return false }")
	g.L("")
	g.L("// Sys 实现 fs.FileInfo。")
	g.L("func (i fileInfo) Sys() any { return nil }")
	g.L("")
	g.L("// dirEntry 是 fs.DirEntry 的最小实现。")
	g.L("type dirEntry string")
	g.L("")
	g.L("// Name 实现 fs.DirEntry。")
	g.L("func (d dirEntry) Name() string { return string(d) }")
	g.L("")
	g.L("// IsDir 实现 fs.DirEntry。")
	g.L("func (dirEntry) IsDir() bool { return false }")
	g.L("")
	g.L("// Type 实现 fs.DirEntry。")
	g.L("func (dirEntry) Type() fs.FileMode { return 0o444 }")
	g.L("")
	g.L("// Info 实现 fs.DirEntry。")
	g.L("func (d dirEntry) Info() (fs.FileInfo, error) {")
	g.L("\treturn fileInfo{name: string(d), size: int64(len(migrationFiles[string(d)]))}, nil")
	g.L("}")

	src, err := g.Bytes()
	if err != nil {
		return Artifact{}, err
	}
	return Artifact{Path: "services/" + svc.Name + "/model/migrations/migrations.go", Content: src, Policy: Overwrite}, nil
}

// sqliteDDL 把表结构转写成 SQLite 建表语句。
func sqliteDDL(t sqlmodel.Table) string {
	var b strings.Builder
	b.WriteString("CREATE TABLE IF NOT EXISTS `" + t.Name + "` (\n")
	for _, c := range t.Columns {
		b.WriteString("  `" + c.Name + "` " + c.SQLType)
		if c.NotNull {
			b.WriteString(" NOT NULL")
		}
		if c.Default != "" && !c.AutoInc {
			b.WriteString(" DEFAULT " + c.Default)
		}
		if c.AutoInc {
			b.WriteString(" PRIMARY KEY AUTOINCREMENT")
		}
		b.WriteString(",\n")
	}
	if t.PK != "" && !hasAutoInc(t) {
		b.WriteString("  PRIMARY KEY (`" + t.PK + "`)\n")
	} else if strings.HasSuffix(b.String(), ",\n") {
		s := b.String()
		b.Reset()
		b.WriteString(strings.TrimSuffix(s, ",\n") + "\n")
	}
	b.WriteString(");\n")
	return b.String()
}
