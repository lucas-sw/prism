package sqlmodel

import "testing"

const sqliteDDL = `CREATE TABLE IF NOT EXISTS opss_ota (
    taskid          TEXT NOT NULL PRIMARY KEY,  -- 升级任务编号
    filename        TEXT NOT NULL,              -- 升级包文件名
    stage           INTEGER NOT NULL DEFAULT 1 CHECK (stage IN (1, 2)),
    result          TEXT,                       -- 执行结果

    -- 行注释
    createtime      INTEGER NOT NULL,
    CHECK (result IS NOT NULL)
);`

func TestParseSQLiteStyle(t *testing.T) {
	tables, err := Parse(sqliteDDL)
	if err != nil {
		t.Fatal(err)
	}
	if len(tables) != 1 {
		t.Fatalf("want 1 table, got %d", len(tables))
	}
	tb := tables[0]
	if tb.Name != "opss_ota" {
		t.Fatalf("表名: %q", tb.Name)
	}
	if tb.PK != "taskid" {
		t.Fatalf("主键应识别行内 PRIMARY KEY，得到 %q", tb.PK)
	}
	byName := map[string]Column{}
	for _, c := range tb.Columns {
		byName[c.Name] = c
	}
	if len(tb.Columns) != 5 {
		t.Fatalf("列数 = %d（CHECK 不应被当成列）: %+v", len(tb.Columns), tb.Columns)
	}
	if byName["taskid"].Comment != "升级任务编号" {
		t.Fatalf("行注释未生效: %q", byName["taskid"].Comment)
	}
	if !byName["taskid"].NotNull {
		t.Fatal("PRIMARY KEY 隐含 NOT NULL")
	}
	if byName["stage"].Default != "1" {
		t.Fatalf("DEFAULT: %q", byName["stage"].Default)
	}
	if _, ok := byName["--"]; ok {
		t.Fatal("行注释被当成了列")
	}
}
