package internal

import (
	"io/fs"
	"sort"
	"strings"

	"bty/assets"
	"go.xrfang.cn/act"
)

// SchemaSQL 按文件名排序拼接指定部署形态（含公共 config）的内置 DDL 文本。
// 用于把"期望结构"交给外部（如升级流程）参考。
func SchemaSQL(group string) (string, error) {
	return fsSchemaSQL(&schemaFS{group: group})
}

// TasksSchemaSQL 拼接 assets/schema/tasks 的内置 DDL 文本。
func TasksSchemaSQL() (string, error) {
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	if err != nil {
		return "", err
	}
	return fsSchemaSQL(sub)
}

// fsSchemaSQL 遍历 fsys 下所有 .sql，按路径排序拼接并附来源注释。
func fsSchemaSQL(fsys fs.FS) (s string, err error) {
	defer act.Catch(&err)
	var names []string
	act.Assert(fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".sql") {
			names = append(names, p)
		}
		return nil
	}))
	sort.Strings(names)
	var sb strings.Builder
	for _, n := range names {
		var b []byte
		act.Ensure(fs.ReadFile(fsys, n)).Scan(&b)
		sb.WriteString("-- " + n + "\n")
		sb.Write(b)
		sb.WriteString("\n\n")
	}
	return sb.String(), nil
}

// ObjectSQL 从指定部署形态（含公共 config）的内置 DDL 中提取单个对象
// （table/index/trigger/view）的 CREATE 语句原文。找不到返回空串。
// trigger 体内含分号，按"END; 独占一行"的文件约定结束语句，不能裸按 ; 切分。
func ObjectSQL(group, kind, name string) (string, error) {
	sub, err := fs.Sub(&schemaFS{group: group}, ".")
	if err != nil {
		return "", err
	}
	return objectSQL(sub, kind, name)
}

// TasksObjectSQL 从 assets/schema/tasks 的内置 DDL 中提取单个对象的 CREATE 语句原文。
func TasksObjectSQL(kind, name string) (string, error) {
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	if err != nil {
		return "", err
	}
	return objectSQL(sub, kind, name)
}

// objectSQL 在 fsys 全部 .sql 中查找 kind+name 匹配的 CREATE 语句。
func objectSQL(fsys fs.FS, kind, name string) (stmt string, err error) {
	defer act.Catch(&err)
	var names []string
	act.Assert(fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".sql") {
			names = append(names, p)
		}
		return nil
	}))
	sort.Strings(names)
	for _, n := range names {
		var b []byte
		act.Ensure(fs.ReadFile(fsys, n)).Scan(&b)
		for _, stmt := range splitStatements(string(b)) {
			if matchObject(stmt, kind, name) {
				return stmt, nil
			}
		}
	}
	return "", nil
}

// splitStatements 把 SQL 文本按语句切分：普通语句以行尾 ; 结束；
// trigger 体内允许分号，以独占一行的 END; 结束（本项目 schema 文件的统一写法）。
func splitStatements(text string) []string {
	var stmts []string
	var cur []string
	inTrigger := false
	for line := range strings.SplitSeq(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if cur == nil && trimmed == "" {
			continue
		}
		cur = append(cur, line)
		upper := strings.ToUpper(trimmed)
		if !inTrigger && strings.HasPrefix(upper, "CREATE TRIGGER") {
			inTrigger = true
			continue
		}
		if inTrigger {
			if upper == "END;" {
				inTrigger = false
				stmts = append(stmts, strings.Join(cur, "\n"))
				cur = nil
			}
			continue
		}
		if strings.HasSuffix(trimmed, ";") {
			stmts = append(stmts, strings.Join(cur, "\n"))
			cur = nil
		}
	}
	return stmts
}

// matchObject 判断一条 CREATE 语句是否为指定 kind+name 的对象定义。
func matchObject(stmt, kind, name string) bool {
	// 语句前可能附着注释行（splitStatements 把 CREATE 前的注释并入语句），先剔除再解析
	var lines []string
	for ln := range strings.SplitSeq(stmt, "\n") {
		if strings.HasPrefix(strings.TrimSpace(ln), "--") {
			continue
		}
		lines = append(lines, ln)
	}
	fields := strings.Fields(strings.ToUpper(strings.Join(lines, " ")))
	// CREATE [UNIQUE] <KIND> [IF NOT EXISTS] <name> ...
	i := 0
	if len(fields) == 0 || fields[i] != "CREATE" {
		return false
	}
	i++
	if i < len(fields) && fields[i] == "UNIQUE" {
		i++
	}
	if i >= len(fields) || fields[i] != strings.ToUpper(kind) {
		return false
	}
	i++
	if i+1 < len(fields) && fields[i] == "IF" && fields[i+1] == "NOT" {
		i += 2
		if i < len(fields) && fields[i] == "EXISTS" {
			i++
		}
	}
	if i >= len(fields) {
		return false
	}
	return strings.EqualFold(strings.Trim(fields[i], "`\"[]'"), name)
}
