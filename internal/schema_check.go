package internal

import (
	"database/sql"
	"fmt"
	"io/fs"
	"sort"
	"strconv"
	"strings"

	"bty/assets"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/dbop/v2/sqlite"
	_ "modernc.org/sqlite"
)

// SchemaDiffItem 描述一处「真实库相对内置 DDL」的结构差异。
type SchemaDiffItem struct {
	Kind   string `json:"kind"`  // table / index / trigger / view
	Name   string `json:"name"`  // 对象名
	Table  string `json:"table"` // 所属表（index/trigger/view）；表本身为空
	Detail string `json:"detail"`
	// Fatal 表示差异会导致运行行为异常（仅表结构）；index/trigger/view 差异仅提示。
	// 注意：Fatal 不再作为安装/升级门的判据。门的判据统一为：agent 侧用
	// SchemaProbe.Blocking()（SelfHealable，可自愈放行），gateway 侧用 Changed()
	// （gateway 无动态 DB 升级，任何差异均需人工迁移）。
	Fatal bool `json:"fatal,omitempty"`
	// SelfHealable 表示可自愈 = 下次启动 dbop.InitTables 会自动补齐（CREATE ... IF NOT EXISTS
	// 在单事务内重放全部 DDL，缺失对象启动即建出）。缺失对象为 true，例外：缺失的
	// UNIQUE 索引若目标表已有存量数据则降级为 false（重复值会使 CREATE UNIQUE INDEX
	// 失败，见 G4）。表列/约束不一致、
	// 索引定义不一致、view/trigger 定义不一致、多余对象均为 false（IF NOT EXISTS 不更新
	// 已存在对象、也不删除多余对象，放行会导致装完崩溃重启循环）。
	SelfHealable bool `json:"self_healable,omitempty"`
}

// schemaObject 是 sqlite_master 中一个对象的结构快照。
type schemaObject struct {
	kind  string
	name  string
	table string
	sql   string // 归一化后的定义文本
}

// normalizeSQL 去掉 IF NOT EXISTS 并折叠空白，使「真实库存下的 DDL 文本」与
// 「内置 DDL 文本」可直接比较（SQLite 原样保留建对象时的语句文本）。
func normalizeSQL(s string) string {
	s = strings.ReplaceAll(s, "IF NOT EXISTS", "")
	return strings.Join(strings.Fields(s), " ")
}

// readSchemaObjects 读取库中所有 table/index/trigger（跳过 sqlite_* 自动索引与 sql 为空的对象）。
func readSchemaObjects(db *sql.DB) (m map[string]schemaObject, err error) {
	defer act.Catch(&err)
	rows := act.Ensure(db.Query(`SELECT type, name, tbl_name, sql FROM sqlite_master
		WHERE sql IS NOT NULL AND name NOT LIKE 'sqlite_%'`)).Get[*sql.Rows](0)
	defer rows.Close()
	m = map[string]schemaObject{}
	for rows.Next() {
		var typ, name, tbl, sqlText string
		act.Assert(rows.Scan(&typ, &name, &tbl, &sqlText))
		if typ != "table" && typ != "index" && typ != "trigger" && typ != "view" {
			continue
		}
		m[typ+":"+name] = schemaObject{kind: typ, name: name, table: tbl, sql: normalizeSQL(sqlText)}
	}
	act.Assert(rows.Err())
	return m, nil
}

// columnSig 把 DescribeTable 结果归一化为可比字符串（按列名索引，忽略列顺序）。
func columnSig(cols []dbop.ColumnInfo) map[string]string {
	m := map[string]string{}
	for _, c := range cols {
		dflt := ""
		if c.Default != nil {
			dflt = fmt.Sprintf("%v", c.Default)
		}
		m[c.Name] = strings.Join([]string{
			strings.ToUpper(strings.TrimSpace(c.DataType)),
			strconv.FormatBool(!c.Nullable),
			strconv.Itoa(c.PK),
			dflt,
		}, "|")
	}
	return m
}

// sortedColumnNames 返回列签名的列名并排序，保证差异描述稳定。
func sortedColumnNames(m map[string]string) []string {
	names := make([]string, 0, len(m))
	for n := range m {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// diffTableColumns 双向对比期望表与真实表的列集合与表级约束：
// 缺列、多余列、列定义不一致、CHECK/外键/UNIQUE/生成列/AUTOINCREMENT 不一致都报告。
// 按列名索引，列顺序不参与比对；一致时返回空串。
func diffTableColumns(actual, expected *sql.DB, table string) (string, error) {
	ec := columnSig(sqlite.DescribeTable(expected, "", table))
	ac := columnSig(sqlite.DescribeTable(actual, "", table))
	var issues []string
	for _, n := range sortedColumnNames(ec) {
		a, ok := ac[n]
		if !ok {
			issues = append(issues, "缺列 "+n)
			continue
		}
		if a != ec[n] {
			issues = append(issues, "列 "+n+" 定义不一致")
		}
	}
	for _, n := range sortedColumnNames(ac) {
		if _, ok := ec[n]; !ok {
			issues = append(issues, "多余列 "+n)
		}
	}
	es, err := tableConstraintSig(expected, table)
	if err != nil {
		return "", err
	}
	as, err := tableConstraintSig(actual, table)
	if err != nil {
		return "", err
	}
	if es != as {
		issues = append(issues, "表级约束不一致：期望 "+es+"，实际 "+as+"（表级约束不支持 ALTER，需重建表）")
	}
	return strings.Join(issues, "；"), nil
}

// pragmaIdent 把标识符包成双引号字面量：PRAGMA 语句不支持参数绑定，只能拼接。
func pragmaIdent(s string) string {
	return `"` + strings.ReplaceAll(s, `"`, `""`) + `"`
}

// indexSig 返回索引的语义签名：唯一性、是否部分索引、索引列（列名/排序规则/升降序）、
// 部分索引的 WHERE 谓词。表达式索引的索引列名不可得，退化为归一化定义文本。
func indexSig(db *sql.DB, index string) (sig string, err error) {
	defer act.Catch(&err)
	var table, ddl string
	act.Assert(db.QueryRow(`SELECT tbl_name, sql FROM sqlite_master WHERE type='index' AND name=?`, index).
		Scan(&table, &ddl))
	var unique, partial int
	found := false
	rows := act.Ensure(db.Query("PRAGMA index_list(" + pragmaIdent(table) + ")")).Get[*sql.Rows](0)
	defer rows.Close()
	for rows.Next() {
		var seq int
		var name, origin string
		var u, p int
		act.Assert(rows.Scan(&seq, &name, &u, &origin, &p))
		if name == index {
			unique, partial, found = u, p, true
		}
	}
	act.Assert(rows.Err())
	if !found {
		return "", fmt.Errorf("索引 %s 不在表 %s 的索引列表中", index, table)
	}
	cols, hasExpr, err := indexColumns(db, index)
	if err != nil {
		return "", err
	}
	if hasExpr {
		return normalizeSQL(ddl), nil
	}
	specs := make([]string, 0, len(cols))
	for _, c := range cols {
		spec := c.name
		if c.collation != "" {
			spec += " COLLATE " + strings.ToUpper(c.collation)
		}
		if c.desc {
			spec += " DESC"
		} else {
			spec += " ASC"
		}
		specs = append(specs, spec)
	}
	where := indexWhereClause(ddl)
	return fmt.Sprintf("unique=%d partial=%d cols=(%s) where=%s",
		unique, partial, strings.Join(specs, ","), where), nil
}

// diffIndex 双向比对同名索引的语义签名，一致时返回空串。
func diffIndex(actual, expected *sql.DB, name string) (string, error) {
	es, err := indexSig(expected, name)
	if err != nil {
		return "", err
	}
	as, err := indexSig(actual, name)
	if err != nil {
		return "", err
	}
	if es == as {
		return "", nil
	}
	return "期望 " + es + "，实际 " + as + "（索引不支持 ALTER，需 DROP 后重建）", nil
}

// tableRowCount 返回表的行数；表不存在视为 0 行。
func tableRowCount(db *sql.DB, table string) (int64, error) {
	var n int64
	// 表名来自 sqlite_master，无法参数化；用引号转义防御
	err := db.QueryRow(fmt.Sprintf(`SELECT COUNT(*) FROM "%s"`, strings.ReplaceAll(table, `"`, `""`))).Scan(&n)
	if err != nil && strings.Contains(err.Error(), "no such table") {
		return 0, nil
	}
	return n, err
}

// DiffSchema 双向比对真实库与期望结构：缺对象、多余对象、定义不一致都报告。
func DiffSchema(actual, expected *sql.DB) (diffs []SchemaDiffItem, err error) {
	defer act.Catch(&err)
	exp := act.Ensure(readSchemaObjects(expected)).Get[map[string]schemaObject](0)
	actObjs := act.Ensure(readSchemaObjects(actual)).Get[map[string]schemaObject](0)
	keys := make([]string, 0, len(exp))
	for k := range exp {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		e := exp[k]
		a, ok := actObjs[k]
		if !ok {
			item := SchemaDiffItem{Kind: e.kind, Name: e.name, Table: e.table, Detail: "缺失", Fatal: e.kind == "table", SelfHealable: true}
			// G4：缺失的 UNIQUE 索引并非总是可自愈——若目标表已有存量数据，启动时
			// InitTables 重放 CREATE UNIQUE INDEX 可能因重复值失败（act.Catch 转错误
			// 后 Assert 崩溃）。降级为不可自愈，走人工迁移。空表无此风险，仍可自愈。
			if e.kind == "index" && strings.Contains(strings.ToUpper(e.sql), "UNIQUE") {
				n := act.Ensure(tableRowCount(actual, e.table)).Get[int64](0)
				if n > 0 {
					item.SelfHealable = false
					item.Detail = fmt.Sprintf("缺失 UNIQUE 索引，且表 %s 已有 %d 行存量数据，CREATE UNIQUE INDEX 可能因重复值失败，需人工迁移", e.table, n)
				}
			}
			diffs = append(diffs, item)
			continue
		}
		if e.sql == a.sql {
			continue
		}
		// 表按列语义比对，索引按唯一性/部分索引/列序列比对，其余比归一化文本
		switch e.kind {
		case "table":
			d := act.Ensure(diffTableColumns(actual, expected, e.name)).Get[string](0)
			if d != "" {
				diffs = append(diffs, SchemaDiffItem{Kind: e.kind, Name: e.name, Table: e.table, Detail: d, Fatal: true})
			}
		case "index":
			d := act.Ensure(diffIndex(actual, expected, e.name)).Get[string](0)
			if d != "" {
				diffs = append(diffs, SchemaDiffItem{Kind: e.kind, Name: e.name, Table: e.table, Detail: d, SelfHealable: false})
			}
		default:
			// 视图/触发器没有可用的 PRAGMA，只能比对归一化定义文本，这是 SQLite 能力边界
			diffs = append(diffs, SchemaDiffItem{Kind: e.kind, Name: e.name, Table: e.table,
				Detail: "期望 " + e.sql + "，实际 " + a.sql, SelfHealable: false})
		}
	}
	// 真实库中多出的对象同样记为差异
	extras := make([]string, 0, len(actObjs))
	for k := range actObjs {
		if _, ok := exp[k]; ok {
			continue
		}
		extras = append(extras, k)
	}
	sort.Strings(extras)
	for _, k := range extras {
		a := actObjs[k]
		diffs = append(diffs, SchemaDiffItem{Kind: a.kind, Name: a.name, Table: a.table, Detail: "多余", Fatal: a.kind == "table", SelfHealable: false})
	}
	return diffs, nil
}

// applyDDLStrict 把 fsys 下的 DDL 逐条应用到 db，任何一条建不出来都返回错误。
// 期望结构必须完整：索引/触发器建不出来若被静默跳过，会导致比对时误报「多余」。
func applyDDLStrict(db *sql.DB, fsys fs.FS) error {
	return fs.WalkDir(fsys, ".", func(p string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		b, err := fs.ReadFile(fsys, p)
		if err != nil {
			return err
		}
		for _, stmt := range splitSQL(string(b)) {
			if _, err := db.Exec(stmt); err != nil {
				return fmt.Errorf("%s: %w", p, err)
			}
		}
		return nil
	})
}

// canonicalDB 把 fsys 的 DDL 应用到内存 sqlite，得到「期望结构」。
// 连接池上限设为 1：:memory: 每个连接是独立库，必须复用同一连接才能看到建出的表。
func canonicalDB(fsys fs.FS) (*sql.DB, error) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err := applyDDLStrict(db, fsys); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

// DiffDB 用已打开的库连接 db 与指定部署形态（group）的内置 DDL 比对。
func DiffDB(actual *sql.DB, group string) ([]SchemaDiffItem, error) {
	expected, err := canonicalDB(&schemaFS{group: group})
	if err != nil {
		return nil, err
	}
	defer expected.Close()
	return DiffSchema(actual, expected)
}

// DiffTasksDB 用已打开的 tasks.db 连接与 assets/schema/tasks 内置 DDL 比对。
func DiffTasksDB(actual *sql.DB) ([]SchemaDiffItem, error) {
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	if err != nil {
		return nil, err
	}
	expected, err := canonicalDB(sub)
	if err != nil {
		return nil, err
	}
	defer expected.Close()
	return DiffSchema(actual, expected)
}

// DiffBackupIndexDB 用已打开的 backup_index.db 连接与 assets/schema/backup_index 内置 DDL 比对。
// 用 fs.Sub 而非 schemaFS{group:...}：后者会把 schema 根目录的 config.sql/device.sql 一并带入。
func DiffBackupIndexDB(actual *sql.DB) ([]SchemaDiffItem, error) {
	sub, err := fs.Sub(assets.Schema, "schema/backup_index")
	if err != nil {
		return nil, err
	}
	expected, err := canonicalDB(sub)
	if err != nil {
		return nil, err
	}
	defer expected.Close()
	return DiffSchema(actual, expected)
}
