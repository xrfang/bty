package internal

import (
	"testing"

	"go.xrfang.cn/act"
)

// blockingProbe 构造一个 SchemaProbe 用于验证 Blocking() 判定。
func blockingProbe(diffs ...SchemaDiffItem) SchemaProbe {
	p := SchemaProbe{Diffs: []SchemaProbeDiff{}}
	for _, d := range diffs {
		p.Diffs = append(p.Diffs, SchemaProbeDiff{SchemaDiffItem: d})
	}
	return p
}

// TestBlockingOnlyNonSelfHealable 只有不可自愈差异才阻断；纯新增对象放行。
func TestBlockingOnlyNonSelfHealable(t *testing.T) {
	if blockingProbe().Blocking() {
		t.Fatal("无差异不应阻断")
	}
	// 纯新增对象（缺失表/索引/视图/触发器）均可自愈，不阻断
	if p := blockingProbe(
		SchemaDiffItem{Kind: "table", Name: "users", Detail: "缺失", SelfHealable: true},
		SchemaDiffItem{Kind: "index", Name: "idx", Table: "users", Detail: "缺失", SelfHealable: true},
		SchemaDiffItem{Kind: "view", Name: "v", Table: "users", Detail: "缺失", SelfHealable: true},
		SchemaDiffItem{Kind: "trigger", Name: "g", Table: "users", Detail: "缺失", SelfHealable: true},
	); p.Blocking() {
		t.Fatalf("纯新增对象不应阻断：%+v", p.Diffs)
	}
	// 任一不可自愈差异即阻断
	for _, d := range []SchemaDiffItem{
		{Kind: "table", Name: "t", Detail: "缺列 x"},
		{Kind: "index", Name: "i", Table: "t", Detail: "定义不一致"},
		{Kind: "view", Name: "v", Detail: "定义不一致"},
		{Kind: "trigger", Name: "g", Table: "t", Detail: "定义不一致"},
		{Kind: "table", Name: "stray", Detail: "多余"},
		{Kind: "index", Name: "stray_i", Table: "t", Detail: "多余"},
		// cmd_schema.go 的合成项（库文件不存在/打开失败/比对失败）零值必须阻断
		{Kind: "db", Name: "botany.db", Detail: "库文件不存在"},
	} {
		if p := blockingProbe(
			SchemaDiffItem{Kind: "table", Name: "new_t", Detail: "缺失", SelfHealable: true}, d,
		); !p.Blocking() {
			t.Fatalf("差异 %+v 应阻断", d)
		}
		if p := blockingProbe(d); !p.Blocking() {
			t.Fatalf("仅差异 %+v 也应阻断", d)
		}
	}
}

// TestDiffSchemaMissingObjectsSelfHealable 缺失表/索引/视图/触发器必须标为可自愈，
// 且整体 Blocking()=false（门放行，启动时 InitTables 自动补齐）。
func TestDiffSchemaMissingObjectsSelfHealable(t *testing.T) {
	expected := memDB(t, map[string]string{
		"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);",
		"1_u.sql": "CREATE TABLE u (x TEXT);",
		"2_i.sql": "CREATE INDEX i ON t(b);",
		"3_v.sql": "CREATE VIEW v AS SELECT a FROM t;",
		"4_g.sql": "CREATE TRIGGER g AFTER INSERT ON t BEGIN UPDATE t SET a = 'x' WHERE a = 'y'; END;",
	})
	// 真实库只有表 t：表 u 与索引/视图/触发器全部缺失
	actual := memDB(t, map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);"})

	diffs, err := DiffSchema(actual, expected)
	act.Assert(err)
	if len(diffs) == 0 {
		t.Fatal("应检出缺失对象差异")
	}
	for _, d := range diffs {
		if d.Detail != "缺失" {
			t.Fatalf("差异应为缺失，得到 %+v", d)
		}
		if !d.SelfHealable {
			t.Fatalf("缺失对象应可自愈：%+v", d)
		}
	}
	for _, want := range []struct{ kind, name string }{
		{"table", "u"}, {"index", "i"}, {"view", "v"}, {"trigger", "g"},
	} {
		if findDiff(diffs, want.kind, want.name) == nil {
			t.Fatalf("应检出缺失 %s %s，得到 %+v", want.kind, want.name, diffs)
		}
	}
	probe := SchemaProbe{}
	for _, d := range diffs {
		probe.Diffs = append(probe.Diffs, SchemaProbeDiff{DB: "botany.db", SchemaDiffItem: d})
	}
	if probe.Blocking() {
		t.Fatalf("纯新增对象不应阻断：%+v", probe.Diffs)
	}
	if !probe.Changed() {
		t.Fatal("有差异时 Changed() 应为 true")
	}
}

// TestDiffSchemaNonSelfHealableDiffs 表列不一致、索引定义不一致、view/trigger 定义不一致、
// 多余对象一律 SelfHealable=false（门阻断）。
func TestDiffSchemaNonSelfHealableDiffs(t *testing.T) {
	const tableDDL = "CREATE TABLE t (a TEXT, b TEXT);"
	cases := []struct {
		name      string
		expected  map[string]string
		actual    map[string]string
		kind, obj string
	}{
		{
			"表缺列",
			map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);"},
			map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT);"},
			"table", "t",
		},
		{
			"表多余列",
			map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT);"},
			map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);"},
			"table", "t",
		},
		{
			"索引定义不一致",
			map[string]string{"1_t.sql": tableDDL, "2_i.sql": "CREATE INDEX i ON t(a);"},
			map[string]string{"1_t.sql": tableDDL, "2_i.sql": "CREATE UNIQUE INDEX i ON t(a);"},
			"index", "i",
		},
		{
			"视图定义不一致",
			map[string]string{"1_t.sql": tableDDL, "2_v.sql": "CREATE VIEW v AS SELECT a FROM t;"},
			map[string]string{"1_t.sql": tableDDL, "2_v.sql": "CREATE VIEW v AS SELECT a FROM t WHERE a IS NOT NULL;"},
			"view", "v",
		},
		{
			"触发器定义不一致",
			map[string]string{"1_t.sql": tableDDL, "2_g.sql": "CREATE TRIGGER g AFTER INSERT ON t BEGIN UPDATE t SET a = 'x' WHERE a = 'y'; END;"},
			map[string]string{"1_t.sql": tableDDL, "2_g.sql": "CREATE TRIGGER g AFTER INSERT ON t BEGIN UPDATE t SET a = 'z' WHERE a = 'y'; END;"},
			"trigger", "g",
		},
		{
			"多余表",
			map[string]string{"1_t.sql": tableDDL},
			map[string]string{"1_t.sql": tableDDL, "2_stray.sql": "CREATE TABLE stray (x TEXT);"},
			"table", "stray",
		},
		{
			"多余索引",
			map[string]string{"1_t.sql": tableDDL},
			map[string]string{"1_t.sql": tableDDL, "2_si.sql": "CREATE INDEX si ON t(b);"},
			"index", "si",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expected := memDB(t, c.expected)
			actual := memDB(t, c.actual)
			diffs, err := DiffSchema(actual, expected)
			act.Assert(err)
			d := findDiff(diffs, c.kind, c.obj)
			if d == nil {
				t.Fatalf("应检出 %s %s 差异，得到 %+v", c.kind, c.obj, diffs)
			}
			if d.SelfHealable {
				t.Fatalf("该差异不可自愈，不应放行：%+v", d)
			}
			probe := SchemaProbe{}
			probe.Diffs = append(probe.Diffs, SchemaProbeDiff{DB: "botany.db", SchemaDiffItem: *d})
			if !probe.Blocking() {
				t.Fatalf("不可自愈差异应阻断：%+v", d)
			}
		})
	}
}

// TestDiffSchemaMissingUniqueIndexWithRows G4 回归：缺失 UNIQUE 索引且目标表有存量
// 数据时必须降级为不可自愈（阻断），空表仍可自愈；非 UNIQUE 索引不受影响。
func TestDiffSchemaMissingUniqueIndexWithRows(t *testing.T) {
	expected := memDB(t, map[string]string{
		"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);",
		"2_i.sql": "CREATE UNIQUE INDEX i ON t(a);",
		"3_j.sql": "CREATE INDEX j ON t(b);",
	})

	// 空表：缺失 UNIQUE 索引仍可自愈
	empty := memDB(t, map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);"})
	diffs, err := DiffSchema(empty, expected)
	act.Assert(err)
	for _, name := range []string{"i", "j"} {
		d := findDiff(diffs, "index", name)
		if d == nil {
			t.Fatalf("应检出缺失索引 %s：%+v", name, diffs)
		}
		if !d.SelfHealable {
			t.Fatalf("空表缺失索引 %s 应可自愈：%+v", name, d)
		}
	}

	// 有存量数据：缺失 UNIQUE 索引降级为不可自愈，普通索引仍可自愈
	populated := memDB(t, map[string]string{"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);"})
	if _, err := populated.Exec(`INSERT INTO t (a, b) VALUES ('x', 'y'), ('x', 'z')`); err != nil {
		t.Fatal(err)
	}
	diffs, err = DiffSchema(populated, expected)
	act.Assert(err)
	du := findDiff(diffs, "index", "i")
	if du == nil {
		t.Fatalf("应检出缺失 UNIQUE 索引 i：%+v", diffs)
	}
	if du.SelfHealable {
		t.Fatalf("存量数据下缺失 UNIQUE 索引应不可自愈：%+v", du)
	}
	dn := findDiff(diffs, "index", "j")
	if dn == nil || !dn.SelfHealable {
		t.Fatalf("存量数据下缺失普通索引仍应可自愈：%+v", dn)
	}

	// 探针视角：该差异必须阻断 agent 侧安装门
	probe := SchemaProbe{}
	for _, d := range diffs {
		probe.Diffs = append(probe.Diffs, SchemaProbeDiff{DB: "botany.db", SchemaDiffItem: d})
	}
	if !probe.Blocking() {
		t.Fatalf("存量数据下缺失 UNIQUE 索引应阻断：%+v", probe.Diffs)
	}
}
