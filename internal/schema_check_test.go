package internal

import (
	"bty/assets"
	"database/sql"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	_ "modernc.org/sqlite"
)

// oldConfigDDL 是加入 disabled 列之前的 config 表定义（用于构造"旧库"）。
const oldConfigDDL = `CREATE TABLE config (
    key      TEXT PRIMARY KEY,
    val      TEXT NOT NULL,
    usage    TEXT NOT NULL DEFAULT '',
    redacted INTEGER NOT NULL DEFAULT 0,
    is_multi INTEGER NOT NULL DEFAULT 0
)`

// TestDiffDBDetectsMissingColumn 旧 config 表缺 disabled 列时应被检出。
func TestDiffDBDetectsMissingColumn(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	act.Assert(dbop.InitTables(db, fstest.MapFS{"config.sql": &fstest.MapFile{Data: []byte(oldConfigDDL)}}))

	diffs, err := DiffDB(db, "")
	act.Assert(err)
	if len(diffs) == 0 {
		t.Fatal("应检出 config 表差异")
	}
	found := false
	for _, d := range diffs {
		if d.Kind == "table" && d.Name == "config" {
			found = true
			if !strings.Contains(d.Detail, "disabled") {
				t.Fatalf("差异描述应包含缺列 disabled，得到 %q", d.Detail)
			}
		}
	}
	if !found {
		t.Fatalf("应检出 config 表差异，得到 %+v", diffs)
	}
}

// TestDiffDBClean 按内置 DDL 建库后应无差异（config 作用域）。
func TestDiffDBClean(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	act.Assert(dbop.InitTables(db, &schemaFS{group: ""}))

	diffs, err := DiffDB(db, "")
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("期望无差异，得到 %+v", diffs)
	}
}

// TestDiffTasksDBClean 按 tasks DDL 建库后应无差异。
func TestDiffTasksDBClean(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	act.Assert(err)
	act.Assert(dbop.InitTables(db, sub))

	diffs, err := DiffTasksDB(db)
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("期望无差异，得到 %+v", diffs)
	}
}

// TestDiffBackupIndexDBClean 按 backup_index 内置 DDL 建出的空库（无数据行）必须零差异，
// 且内置 DDL 只能包含 dates/sessions 两表与 idx_sessions_user_date 一个索引。
func TestDiffBackupIndexDBClean(t *testing.T) {
	sub, err := fs.Sub(assets.Schema, "schema/backup_index")
	act.Assert(err)
	// 检查内置 DDL 落成的结构对象清单（过滤 sqlite_ 内部对象：主键自动索引等）
	canonical, err := canonicalDB(sub)
	act.Assert(err)
	defer canonical.Close()
	rows, err := canonical.Query(`SELECT type, name FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' ORDER BY type, name`)
	act.Assert(err)
	var got []string
	for rows.Next() {
		var typ, name string
		act.Assert(rows.Scan(&typ, &name))
		got = append(got, typ+":"+name)
	}
	act.Assert(rows.Err())
	act.Assert(rows.Close())
	want := []string{"index:idx_sessions_user_date", "table:dates", "table:sessions"}
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("内置 backup_index DDL 应只含两表一索引，期望 %v，得到 %v", want, got)
	}

	// 按内置 DDL 建库后与 canonical 比对应无差异
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	act.Assert(dbop.InitTables(db, sub))
	diffs, err := DiffBackupIndexDB(db)
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("期望无差异，得到 %+v", diffs)
	}

	// 完全空库（没有任何表）必须报出缺失表
	empty, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer empty.Close()
	empty.SetMaxOpenConns(1)
	diffs, err = DiffBackupIndexDB(empty)
	act.Assert(err)
	if findDiff(diffs, "table", "dates") == nil || findDiff(diffs, "table", "sessions") == nil {
		t.Fatalf("空库应检出缺失 dates/sessions 表，得到 %+v", diffs)
	}
}

// TestDiffDBTextOnlyDifference 表文本不同（引号/格式）但列结构一致时应零差异。
func TestDiffDBTextOnlyDifference(t *testing.T) {
	ddl := "CREATE TABLE IF NOT EXISTS \"config\" (\"key\" TEXT PRIMARY KEY,\"val\" TEXT NOT NULL,`usage` TEXT NOT NULL DEFAULT '',\"redacted\" INTEGER NOT NULL DEFAULT 0,\"is_multi\" INTEGER NOT NULL DEFAULT 0,\"disabled\" INTEGER NOT NULL DEFAULT 0)"
	deviceDDL := "CREATE TABLE IF NOT EXISTS device (uuid TEXT PRIMARY KEY, identity TEXT NOT NULL, issued INTEGER NOT NULL, used INTEGER NOT NULL);CREATE INDEX IF NOT EXISTS idx_device_identity ON device(identity);"
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	act.Assert(dbop.InitTables(db, fstest.MapFS{
		"config.sql": &fstest.MapFile{Data: []byte(ddl)},
		"device.sql": &fstest.MapFile{Data: []byte(deviceDDL)},
	}))

	diffs, err := DiffDB(db, "")
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("语义一致不应产生差异，得到 %+v", diffs)
	}
}

// memDB 用 ddls 中每个文件的内容建一个内存库。
// 连接池限 1：:memory: 每个连接是独立库，必须复用同一连接。
func memDB(t *testing.T, ddls map[string]string) *sql.DB {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { db.Close() })
	mfs := fstest.MapFS{}
	for name, src := range ddls {
		mfs[name] = &fstest.MapFile{Data: []byte(src)}
	}
	act.Assert(dbop.InitTables(db, mfs))
	return db
}

// findDiff 返回指定 kind:name 的差异项，不存在时返回 nil。
func findDiff(diffs []SchemaDiffItem, kind, name string) *SchemaDiffItem {
	for i := range diffs {
		if diffs[i].Kind == kind && diffs[i].Name == name {
			return &diffs[i]
		}
	}
	return nil
}

// TestDiffSchemaReportsExtraTable 真实库中多出的表必须报为差异。
func TestDiffSchemaReportsExtraTable(t *testing.T) {
	expected := memDB(t, map[string]string{"t.sql": "CREATE TABLE t (a TEXT);"})
	actual := memDB(t, map[string]string{
		"t.sql":     "CREATE TABLE t (a TEXT);",
		"stray.sql": "CREATE TABLE stray (x TEXT);",
	})

	diffs, err := DiffSchema(actual, expected)
	act.Assert(err)
	d := findDiff(diffs, "table", "stray")
	if d == nil {
		t.Fatalf("应检出多余表 stray，得到 %+v", diffs)
	}
	if d.Detail != "多余" {
		t.Fatalf("差异描述应为「多余」，得到 %q", d.Detail)
	}
	if !d.Fatal {
		t.Fatalf("多余表应标记 Fatal，得到 %+v", d)
	}
}

// TestDiffSchemaReportsExtraColumn 真实表多出的列必须报为差异。
func TestDiffSchemaReportsExtraColumn(t *testing.T) {
	expected := memDB(t, map[string]string{"t.sql": "CREATE TABLE t (a TEXT, b TEXT);"})
	actual := memDB(t, map[string]string{"t.sql": "CREATE TABLE t (a TEXT, b TEXT, c TEXT);"})

	diffs, err := DiffSchema(actual, expected)
	act.Assert(err)
	d := findDiff(diffs, "table", "t")
	if d == nil {
		t.Fatalf("应检出 t 表差异，得到 %+v", diffs)
	}
	if !strings.Contains(d.Detail, "多余列 c") {
		t.Fatalf("差异描述应包含多余列 c，得到 %q", d.Detail)
	}
}

// TestDiffSchemaIgnoresColumnOrder 列集合相同、仅定义顺序不同时不报差异。
func TestDiffSchemaIgnoresColumnOrder(t *testing.T) {
	expected := memDB(t, map[string]string{"t.sql": "CREATE TABLE t (a TEXT, b TEXT);"})
	actual := memDB(t, map[string]string{"t.sql": "CREATE TABLE t (b TEXT, a TEXT);"})

	diffs, err := DiffSchema(actual, expected)
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("列顺序不属差异，得到 %+v", diffs)
	}
}

// TestDiffSchemaIndexSemantics 索引按唯一性/列序列语义比对，不看 DDL 文本。
func TestDiffSchemaIndexSemantics(t *testing.T) {
	const tableDDL = "CREATE TABLE t (a TEXT, b TEXT);"
	cases := []struct {
		name     string
		expected string
		actual   string
		wantDiff bool
	}{
		{"文本不同语义等价", "CREATE INDEX i ON t(a,b);", `CREATE INDEX IF NOT EXISTS "i" ON "t" ("a", "b");`, false},
		{"索引列序不同", "CREATE INDEX i ON t(a,b);", "CREATE INDEX i ON t(b,a);", true},
		{"唯一性不同", "CREATE INDEX i ON t(a,b);", "CREATE UNIQUE INDEX i ON t(a,b);", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// 文件名决定 InitTables 的执行顺序，表必须先于索引建立。
			expected := memDB(t, map[string]string{"1_t.sql": tableDDL, "2_i.sql": c.expected})
			actual := memDB(t, map[string]string{"1_t.sql": tableDDL, "2_i.sql": c.actual})

			diffs, err := DiffSchema(actual, expected)
			act.Assert(err)
			d := findDiff(diffs, "index", "i")
			if c.wantDiff && d == nil {
				t.Fatalf("应检出索引差异，得到 %+v", diffs)
			}
			if !c.wantDiff {
				if len(diffs) != 0 {
					t.Fatalf("语义一致不应产生差异，得到 %+v", diffs)
				}
				return
			}
			if d.Fatal {
				t.Fatalf("索引差异不应标记 Fatal，得到 %+v", d)
			}
		})
	}
}

// TestDiffSchemaReportsViewAndTriggerText 视图/触发器只能比定义文本，文本不同即报差异。
func TestDiffSchemaReportsViewAndTriggerText(t *testing.T) {
	const tableDDL = "CREATE TABLE t (a TEXT, b TEXT);"
	// 文件名决定 InitTables 的执行顺序：表、视图、触发器依次建立。
	expected := memDB(t, map[string]string{
		"1_t.sql": "CREATE TABLE t (a TEXT, b TEXT);",
		"2_v.sql": "CREATE VIEW v AS SELECT a FROM t;",
		"3_g.sql": "CREATE TRIGGER g AFTER INSERT ON t BEGIN UPDATE t SET a = 'x' WHERE a = 'y'; END;",
	})
	actual := memDB(t, map[string]string{
		"1_t.sql": tableDDL,
		"2_v.sql": "CREATE VIEW v AS SELECT a FROM t WHERE a IS NOT NULL;",
		"3_g.sql": "CREATE TRIGGER g AFTER INSERT ON t BEGIN UPDATE t SET a = 'z' WHERE a = 'y'; END;",
	})

	diffs, err := DiffSchema(actual, expected)
	act.Assert(err)
	for _, k := range []struct{ kind, name string }{{"view", "v"}, {"trigger", "g"}} {
		d := findDiff(diffs, k.kind, k.name)
		if d == nil {
			t.Fatalf("应检出 %s %s 差异，得到 %+v", k.kind, k.name, diffs)
		}
		if !strings.Contains(d.Detail, "期望") || !strings.Contains(d.Detail, "实际") {
			t.Fatalf("差异描述应给出期望与实际文本，得到 %q", d.Detail)
		}
	}
}

// TestDiffDBReportsOtherGroupObjects serve 与 gateway 禁止共用 botany.db，
// 对方形态建出的对象必须报为多余，本形态对象缺失也照常报告。
func TestDiffDBReportsOtherGroupObjects(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	act.Assert(dbop.InitTables(db, &schemaFS{group: "gateway"}))

	// 本形态的对象全部齐备，无差异
	diffs, err := DiffDB(db, "gateway")
	act.Assert(err)
	if len(diffs) != 0 {
		t.Fatalf("期望无差异，得到 %+v", diffs)
	}

	// 以 serve 形态看同一库：缺 serve 表，gateway 建出的对象报为多余
	diffs, err = DiffDB(db, "serve")
	act.Assert(err)
	if findDiff(diffs, "table", "agents") == nil || findDiff(diffs, "table", "artifacts") == nil {
		t.Fatalf("gateway 形态的表应报为多余，得到 %+v", diffs)
	}
	if findDiff(diffs, "table", "users") == nil {
		t.Fatalf("应检出缺失的 serve 表 users，得到 %+v", diffs)
	}

	// 未被任何形态声明的对象仍要报为多余
	_, err = db.Exec("CREATE TABLE stray (x TEXT)")
	act.Assert(err)
	diffs, err = DiffDB(db, "gateway")
	act.Assert(err)
	if findDiff(diffs, "table", "stray") == nil {
		t.Fatalf("应检出多余表 stray，得到 %+v", diffs)
	}
}

// TestDiffSchemaIndexDetails 索引的 WHERE 谓词、COLLATE 与升降序都属于语义，必须检出差异。
func TestDiffSchemaIndexDetails(t *testing.T) {
	const tableDDL = "CREATE TABLE t (a TEXT, b TEXT);"
	cases := []struct {
		name     string
		expected string
		actual   string
		wantDiff bool
	}{
		{"部分索引谓词不同", "CREATE INDEX i ON t(a) WHERE b IS NOT NULL;", "CREATE INDEX i ON t(a) WHERE b = 'x';", true},
		{"部分索引有无不同", "CREATE INDEX i ON t(a);", "CREATE INDEX i ON t(a) WHERE b IS NOT NULL;", true},
		{"排序规则不同", "CREATE INDEX i ON t(a COLLATE NOCASE);", "CREATE INDEX i ON t(a COLLATE BINARY);", true},
		{"升降序不同", "CREATE INDEX i ON t(a DESC);", "CREATE INDEX i ON t(a ASC);", true},
		{"仅写法不同", "CREATE INDEX i ON t(a COLLATE NOCASE DESC) WHERE b IS NOT NULL;", `CREATE INDEX IF NOT EXISTS "i" ON "t" ("a" COLLATE NOCASE DESC) WHERE b IS NOT NULL;`, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expected := memDB(t, map[string]string{"1_t.sql": tableDDL, "2_i.sql": c.expected})
			actual := memDB(t, map[string]string{"1_t.sql": tableDDL, "2_i.sql": c.actual})

			diffs, err := DiffSchema(actual, expected)
			act.Assert(err)
			d := findDiff(diffs, "index", "i")
			if c.wantDiff && d == nil {
				t.Fatalf("应检出索引差异，得到 %+v", diffs)
			}
			if !c.wantDiff && len(diffs) != 0 {
				t.Fatalf("语义一致不应产生差异，得到 %+v", diffs)
			}
		})
	}
}

// TestDiffSchemaTableConstraints 表级 CHECK/外键/UNIQUE/生成列/AUTOINCREMENT 不一致必须报出。
func TestDiffSchemaTableConstraints(t *testing.T) {
	cases := []struct {
		name     string
		expected string
		actual   string
		wantDiff bool
	}{
		{
			"CHECK 枚举不同",
			"CREATE TABLE t (a TEXT NOT NULL CHECK (a IN ('x','y')));",
			"CREATE TABLE t (a TEXT NOT NULL CHECK (a IN ('x','z')));",
			true,
		},
		{
			"CHECK 缺失",
			"CREATE TABLE t (a TEXT NOT NULL CHECK (a IN ('x','y')));",
			"CREATE TABLE t (a TEXT NOT NULL);",
			true,
		},
		{
			"外键不同",
			"CREATE TABLE p (id INTEGER PRIMARY KEY);CREATE TABLE t (a INTEGER REFERENCES p(id));",
			"CREATE TABLE p (id INTEGER PRIMARY KEY);CREATE TABLE t (a INTEGER REFERENCES p(id) ON DELETE CASCADE);",
			true,
		},
		{
			"表级 UNIQUE 不同",
			"CREATE TABLE t (a TEXT, b TEXT, UNIQUE(a,b));",
			"CREATE TABLE t (a TEXT, b TEXT, UNIQUE(a));",
			true,
		},
		{
			// UNIQUE 约束的列序不是语义
			"表级 UNIQUE 列序对调",
			"CREATE TABLE t (a TEXT, b TEXT, UNIQUE(a,b));",
			"CREATE TABLE t (a TEXT, b TEXT, UNIQUE(b,a));",
			false,
		},
		{
			"表级 UNIQUE 列集合不同但列数相同",
			"CREATE TABLE t (a TEXT, b TEXT, c TEXT, UNIQUE(a,b));",
			"CREATE TABLE t (a TEXT, b TEXT, c TEXT, UNIQUE(a,c));",
			true,
		},
		{
			// 列级 UNIQUE 与表级 UNIQUE 在 SQLite 里等价：列集合相同即不报差异
			"列级 UNIQUE 与表级 UNIQUE 等价",
			"CREATE TABLE t (a TEXT UNIQUE);",
			"CREATE TABLE t (a TEXT, UNIQUE(a));",
			false,
		},
		{
			"生成列表达式不同",
			"CREATE TABLE t (a INTEGER, c INTEGER GENERATED ALWAYS AS (a*2) STORED);",
			"CREATE TABLE t (a INTEGER, c INTEGER GENERATED ALWAYS AS (a*3) STORED);",
			true,
		},
		{
			// 外键声明顺序不是语义
			"外键声明顺序对调",
			"CREATE TABLE p (id INTEGER PRIMARY KEY);CREATE TABLE t (a INTEGER REFERENCES p(id), b INTEGER REFERENCES p(id));",
			"CREATE TABLE p (id INTEGER PRIMARY KEY);CREATE TABLE t (b INTEGER REFERENCES p(id), a INTEGER REFERENCES p(id));",
			false,
		},
		{
			"生成列存储方式不同",
			"CREATE TABLE t (a INTEGER, c INTEGER GENERATED ALWAYS AS (a*2) STORED);",
			"CREATE TABLE t (a INTEGER, c INTEGER GENERATED ALWAYS AS (a*2) VIRTUAL);",
			true,
		},
		{
			"AUTOINCREMENT 缺失",
			"CREATE TABLE t (id INTEGER PRIMARY KEY AUTOINCREMENT);",
			"CREATE TABLE t (id INTEGER PRIMARY KEY);",
			true,
		},
		{
			"仅写法不同",
			`CREATE TABLE "t" ("a" TEXT NOT NULL CHECK (a IN ('x','y')));`,
			"CREATE TABLE t (a TEXT NOT NULL CHECK (a IN ('x', 'y')));",
			false,
		},
		{
			// 带约束名的表级 CHECK 与匿名写法同义，仍必须能比出内容差异
			"命名表级 CHECK 缺失",
			"CREATE TABLE t (a TEXT, CONSTRAINT ck CHECK (a IN ('x')));",
			"CREATE TABLE t (a TEXT);",
			true,
		},
		{
			"命名表级 CHECK 与匿名等价",
			"CREATE TABLE t (a TEXT, CONSTRAINT ck CHECK (a IN ('x')));",
			"CREATE TABLE t (a TEXT, CHECK (a IN ('x')));",
			false,
		},
		{
			// 表达式里的双引号/反引号是标识符引号，剥掉后与裸标识符等价
			"标识符引号写法",
			"CREATE TABLE t (a TEXT, CHECK (`a` IN ('x')));",
			`CREATE TABLE t (a TEXT, CHECK ("a" IN ('x')));`,
			false,
		},
		{
			// SQLite 的关键字与标识符大小写不敏感，写法不同不算语义差异
			"关键字与标识符大小写",
			"CREATE TABLE t (a TEXT NOT NULL CHECK (a IN ('x','y')));",
			"create table t (a text not null check (a in('x','y')));",
			false,
		},
		{
			// 字符串字面量区分大小写，内容是语义的一部分
			"字符串字面量大小写",
			"CREATE TABLE t (a TEXT CHECK (a IN ('A','b')));",
			"CREATE TABLE t (a TEXT CHECK (a IN ('a','B')));",
			true,
		},
		{
			"字符串字面量不同",
			"CREATE TABLE t (a TEXT CHECK (a<>'x'));",
			"CREATE TABLE t (a TEXT CHECK (a<>'y'));",
			true,
		},
		{
			// 注释里的关键字不是 SQL 语义，剥掉注释后与无注释写法等价
			"注释里的关键字不算约束",
			"CREATE TABLE t (\n  a TEXT, -- 备注 CHECK (a IN ('x'))\n  b TEXT\n);",
			"CREATE TABLE t (a TEXT, b TEXT);",
			false,
		},
		{
			"注释不影响检出真实差异",
			"CREATE TABLE t (\n  a TEXT, /* 块注释 AS (x) */\n  b TEXT,\n  CHECK (a IN ('x','y'))\n);",
			"CREATE TABLE t (a TEXT, b TEXT, CHECK (a IN ('x','z')));",
			true,
		},
		{
			// 注释里的 AS (...) 不是生成列（字面量里的由 parseTableDefs 单测覆盖）
			"注释里的 AS 不当生成列",
			"CREATE TABLE t (\n  a TEXT DEFAULT 'AS (x)',\n  b TEXT\n);",
			"CREATE TABLE t (\n  a TEXT DEFAULT 'AS (x)',\n  b TEXT -- AS (y)\n);",
			false,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			expected := memDB(t, map[string]string{"1_t.sql": c.expected})
			actual := memDB(t, map[string]string{"1_t.sql": c.actual})

			diffs, err := DiffSchema(actual, expected)
			act.Assert(err)
			d := findDiff(diffs, "table", "t")
			if c.wantDiff {
				if d == nil {
					t.Fatalf("应检出 t 表约束差异，得到 %+v", diffs)
				}
				if !strings.Contains(d.Detail, "表级约束不一致") {
					t.Fatalf("差异描述应指出表级约束不一致，得到 %q", d.Detail)
				}
				return
			}
			if len(diffs) != 0 {
				t.Fatalf("语义一致不应产生差异，得到 %+v", diffs)
			}
		})
	}
}

// TestParseTableDefsIgnoresQuotesAndComments 引号内文本与 SQL 注释都不是关键字，
// 只有裸文本里的 CHECK/AS/STORED 参与约束解析。
func TestParseTableDefsIgnoresQuotesAndComments(t *testing.T) {
	ddl := "CREATE TABLE t (\n" +
		"  \"check\" TEXT, -- 注释里的 CHECK (a IN ('y')) 不算约束\n" +
		"  a TEXT DEFAULT 'AS (x)' /* 注释里 AS (a) STORED 也不算 */,\n" +
		"  c INTEGER GENERATED ALWAYS AS (a*2) STORED,\n" +
		"  CHECK (a > 0)\n" +
		");"
	defs, err := parseTableDefs(ddl)
	if err != nil {
		t.Fatalf("解析失败：%v", err)
	}
	byName := map[string]tableDef{}
	var checks []string
	for _, d := range defs {
		byName[d.name] = d
		if d.check != "" {
			checks = append(checks, d.check)
		}
	}
	if len(byName) != 4 {
		t.Fatalf("应解析出 3 列加 1 个表级约束，得到 %d 个：%+v", len(byName), defs)
	}
	if len(checks) != 1 || checks[0] != "a>0" {
		t.Fatalf("只应解析出裸文本里的 CHECK，得到 %v", checks)
	}
	if d := byName["a"]; d.generated != "" || d.storage != "" {
		t.Fatalf("DEFAULT 字符串字面量不是生成列，得到 %+v", d)
	}
	if d := byName["check"]; d.generated != "" || d.check != "" {
		t.Fatalf("引号内标识符不是关键字，得到 %+v", d)
	}
	if d := byName["c"]; d.generated != "a*2" || d.storage != "STORED" {
		t.Fatalf("真实生成列应被解析，得到 %+v", d)
	}

	// 字符串字面量里的 -- 与 /* 不是注释；真正的注释要被剥掉
	got := stripSQLComments("a TEXT DEFAULT '--x', /* 注释 */ b TEXT -- 尾巴")
	if !strings.Contains(got, "'--x'") {
		t.Fatalf("字符串字面量应原样保留，得到 %q", got)
	}
	if strings.Contains(got, "注释") || strings.Contains(got, "尾巴") {
		t.Fatalf("注释应被剥离，得到 %q", got)
	}
}

// TestNormalizeExprCaseFolding 关键字与标识符折叠大小写，单引号字符串字面量区分大小写。
func TestNormalizeExprCaseFolding(t *testing.T) {
	if got := normalizeExpr("CHECK (A IN('x'))"); got != "check(a in('x'))" {
		t.Fatalf("关键字与标识符应折叠为小写、字面量原样保留，得到 %q", got)
	}
	if a, b := normalizeExpr("CHECK (A IN ('x'))"), normalizeExpr("check (a in ('x'))"); a != b {
		t.Fatalf("同义写法应归一化为同一结果，得到 %q 与 %q", a, b)
	}
	if a, b := normalizeExpr("a IN ('A')"), normalizeExpr("a IN ('a')"); a == b {
		t.Fatalf("字符串字面量区分大小写，不应归一化到同一结果，均为 %q", a)
	}
	// 反引号/双引号标识符剥掉引号后同样折叠
	if got := normalizeExpr("`A` + \"B\""); got != "a+b" {
		t.Fatalf("引号标识符应剥引号并折叠大小写，得到 %q", got)
	}
	// 非 ASCII 字符不参与折叠（SQLite 的标识符大小写不敏感仅限 ASCII）
	if got := normalizeExpr("Ä"); got != "Ä" {
		t.Fatalf("非 ASCII 字符应原样保留，得到 %q", got)
	}
}

// TestApplyDDLStrictErrors 期望 DDL 中的索引建不出来时必须报错，不能静默跳过。
func TestApplyDDLStrictErrors(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	mfs := fstest.MapFS{
		"t.sql": &fstest.MapFile{Data: []byte("CREATE TABLE t (a TEXT);\nCREATE INDEX bad ON t(nonexistent);")},
	}
	if err := applyDDLStrict(db, mfs); err == nil {
		t.Fatal("索引建不出来时应返回错误")
	}
}

// TestDiffTasksDBDetectsStatusCheck tasks 表 status 的 CHECK 枚举多出取值时必须报出差异。
// 这模拟真实库 tasks.db 的历史遗留：status 允许 'waiting'，而内置 DDL 不允许。
func TestDiffTasksDBDetectsStatusCheck(t *testing.T) {
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	act.Assert(err)
	entries, err := fs.ReadDir(sub, ".")
	act.Assert(err)
	mfs := fstest.MapFS{}
	for _, e := range entries {
		b, err := fs.ReadFile(sub, e.Name())
		act.Assert(err)
		if e.Name() == "tasks.sql" {
			b = []byte(strings.Replace(string(b), "onhold','abandoned')", "onhold','abandoned','waiting')", 1))
		}
		mfs[e.Name()] = &fstest.MapFile{Data: b}
	}
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	db.SetMaxOpenConns(1)
	act.Assert(dbop.InitTables(db, mfs))

	diffs, err := DiffTasksDB(db)
	act.Assert(err)
	d := findDiff(diffs, "table", "tasks")
	if d == nil {
		t.Fatalf("应检出 tasks 表差异，得到 %+v", diffs)
	}
	if !strings.Contains(d.Detail, "表级约束不一致") {
		t.Fatalf("差异描述应指出表级约束不一致，得到 %q", d.Detail)
	}
	if !strings.Contains(d.Detail, "waiting") {
		t.Fatalf("差异描述应体现 CHECK 多出的 waiting，得到 %q", d.Detail)
	}
}

// TestDiffTasksDBFileWithLegacyStatusCheck 在临时目录里按内置 tasks DDL 建出真实文件库，
// 只把 status 的 CHECK 多放宽一个取值来模拟历史遗留库，验证文件库路径下的比对能检出差异。
func TestDiffTasksDBFileWithLegacyStatusCheck(t *testing.T) {
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	act.Assert(err)
	entries, err := fs.ReadDir(sub, ".")
	act.Assert(err)
	mfs := fstest.MapFS{}
	for _, e := range entries {
		b, err := fs.ReadFile(sub, e.Name())
		act.Assert(err)
		if e.Name() == "tasks.sql" {
			b = []byte(strings.Replace(string(b), "onhold','abandoned')", "onhold','abandoned','waiting')", 1))
		}
		mfs[e.Name()] = &fstest.MapFile{Data: b}
	}

	path := t.TempDir() + "/tasks.db"
	db, err := sql.Open("sqlite", path)
	act.Assert(err)
	db.SetMaxOpenConns(1)
	act.Assert(dbop.InitTables(db, mfs))
	act.Assert(db.Close())

	// 重新打开落盘的文件库，确保比对走的是文件而非建表时的同一连接
	db, err = sql.Open("sqlite", path)
	act.Assert(err)
	defer db.Close()
	db.SetMaxOpenConns(1)

	diffs, err := DiffTasksDB(db)
	act.Assert(err)
	d := findDiff(diffs, "table", "tasks")
	if d == nil {
		t.Fatalf("应检出 tasks 表差异，得到 %+v", diffs)
	}
	if !strings.Contains(d.Detail, "waiting") {
		t.Fatalf("差异描述应体现 CHECK 多出的 waiting，得到 %q", d.Detail)
	}
	for _, x := range diffs {
		if x.Detail == "" {
			t.Fatalf("差异项缺少 Detail：%+v", x)
		}
		if x.Kind == "table" && !x.Fatal {
			t.Fatalf("表结构差异必须标 Fatal：%+v", x)
		}
	}
}

// oldScheduleDDL 是删除 run_immediately 列之前的 scheduled_tasks 定义（用于构造"旧库"）。
const oldScheduleDDL = `CREATE TABLE scheduled_tasks (
    id               TEXT PRIMARY KEY,
    user_id          TEXT NOT NULL,
    enabled          INTEGER NOT NULL DEFAULT 1,
    name             TEXT NOT NULL,
    prompt           TEXT NOT NULL,
    model_vendor     TEXT NOT NULL DEFAULT '',
    model_name       TEXT NOT NULL DEFAULT '',
    timeout_minutes  INTEGER NOT NULL DEFAULT 5,
    repeat_type      TEXT NOT NULL CHECK (repeat_type IN ('once','hourly','daily','weekly','monthly')),
    repeat_every     TEXT,
    time_of_day      TEXT,
    once_at          DATETIME,
    run_immediately  INTEGER NOT NULL DEFAULT 0,
    created          DATETIME DEFAULT CURRENT_TIMESTAMP,
    updated          DATETIME DEFAULT CURRENT_TIMESTAMP
)`

// TestDiffDBDetectsRemovedRunImmediately 旧 scheduled_tasks 表仍带 run_immediately 列时应被检出。
func TestDiffDBDetectsRemovedRunImmediately(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	act.Assert(dbop.InitTables(db, fstest.MapFS{"schedule.sql": &fstest.MapFile{Data: []byte(oldScheduleDDL)}}))

	diffs, err := DiffDB(db, "serve")
	act.Assert(err)
	found := false
	for _, d := range diffs {
		if d.Kind == "table" && d.Name == "scheduled_tasks" && strings.Contains(d.Detail, "run_immediately") {
			found = true
		}
	}
	if !found {
		t.Fatalf("应检出 scheduled_tasks 的 run_immediately 列差异，得到 %+v", diffs)
	}
}

// TestDiffDBDetectsLegacyTextTimeColumns 旧库 scheduled_tasks 的 once_at/created/updated
// 仍是 DATETIME（文本时间）时应被检出「列定义不一致」且标 Fatal：
// DATETIME→INTEGER（unix 秒）属于需要人工迁移的表结构变更，不能被当作无差异放过。
func TestDiffDBDetectsLegacyTextTimeColumns(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	act.Assert(err)
	defer db.Close()
	act.Assert(dbop.InitTables(db, fstest.MapFS{"schedule.sql": &fstest.MapFile{Data: []byte(oldScheduleDDL)}}))

	diffs, err := DiffDB(db, "serve")
	act.Assert(err)
	d := findDiff(diffs, "table", "scheduled_tasks")
	if d == nil {
		t.Fatalf("应检出 scheduled_tasks 表差异，得到 %+v", diffs)
	}
	for _, col := range []string{"once_at", "created", "updated"} {
		want := "列 " + col + " 定义不一致"
		if !strings.Contains(d.Detail, want) {
			t.Fatalf("差异描述应包含 %q，得到 %q", want, d.Detail)
		}
	}
	if !d.Fatal {
		t.Fatalf("表列定义不一致必须标 Fatal：%+v", d)
	}
}
