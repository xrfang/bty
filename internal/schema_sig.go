package internal

import (
	"database/sql"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"go.xrfang.cn/act"
)

// tableConstraintSig 汇总一表的表级约束语义：CHECK 表达式、外键、UNIQUE 约束、
// 生成列、AUTOINCREMENT。输出归一化字符串，同语义不同书写应得同一结果。
func tableConstraintSig(db *sql.DB, table string) (sig string, err error) {
	defer act.Catch(&err)
	ddl := act.Ensure(tableDDL(db, table)).Get[string](0)
	defs := act.Ensure(parseTableDefs(ddl)).Get[[]tableDef](0)
	gen := act.Ensure(generatedColumns(db, table)).Get[map[string]int](0)
	var checks []string
	var generated []string
	for _, d := range defs {
		if d.tableLevel {
			// 表级约束只取 CHECK：外键与 UNIQUE 交给 PRAGMA 比对；带约束名时 kind 是
			// "constraint"，所以按是否解析出 CHECK 表达式判断，不能只看 kind
			if d.check != "" {
				checks = append(checks, d.check)
			}
			continue
		}
		if d.check != "" {
			checks = append(checks, d.check)
		}
		if d.generated != "" || gen[d.name] != 0 {
			generated = append(generated, d.name+": "+generatedSig(d, gen))
		}
	}
	fks := act.Ensure(foreignKeySig(db, table)).Get[[]string](0)
	uniq := act.Ensure(uniqueConstraintSig(db, table)).Get[[]string](0)
	sort.Strings(checks)
	sort.Strings(generated)
	ai := "0"
	if hasAutoIncrement(ddl) || hasAutoIncrementSeq(db, table) {
		ai = "1"
	}
	return fmt.Sprintf("check=[%s] fk=[%s] unique=[%s] generated=[%s] autoincrement=%s",
		strings.Join(checks, " | "),
		strings.Join(fks, " | "),
		strings.Join(uniq, " | "),
		strings.Join(generated, " | "),
		ai), nil
}

// tableDDL 读取表的建表语句。
func tableDDL(db *sql.DB, table string) (string, error) {
	var ddl sql.NullString
	err := db.QueryRow(`SELECT sql FROM sqlite_master WHERE type='table' AND name=?`, table).Scan(&ddl)
	if err != nil {
		return "", err
	}
	if !ddl.Valid {
		return "", fmt.Errorf("表 %s 不存在", table)
	}
	return ddl.String, nil
}

// foreignKeySig 用 PRAGMA foreign_key_list 归一化外键定义。
// 该 PRAGMA 的列数随 SQLite 版本变化，按列名取值以兼容。
func foreignKeySig(db *sql.DB, table string) (out []string, err error) {
	defer act.Catch(&err)
	rows := act.Ensure(db.Query("PRAGMA foreign_key_list(" + pragmaIdent(table) + ")")).Get[*sql.Rows](0)
	defer rows.Close()
	cols := act.Ensure(rows.Columns()).Get[[]string](0)
	type fk struct {
		id, seq int
		ref     string
		from    string
		to      string
		onUp    string
		onDel   string
	}
	var list []fk
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		act.Assert(rows.Scan(ptrs...))
		get := func(name string) string {
			for i, c := range cols {
				if c != name {
					continue
				}
				switch v := vals[i].(type) {
				case nil:
					return ""
				case string:
					return v
				case []byte:
					return string(v)
				default:
					return fmt.Sprintf("%v", v)
				}
			}
			return ""
		}
		f := fk{
			ref:   get("table"),
			from:  get("from"),
			to:    get("to"),
			onUp:  get("on_update"),
			onDel: get("on_delete"),
		}
		f.id, _ = strconv.Atoi(get("id"))
		f.seq, _ = strconv.Atoi(get("seq"))
		list = append(list, f)
	}
	act.Assert(rows.Err())
	sort.Slice(list, func(i, j int) bool {
		if list[i].id != list[j].id {
			return list[i].id < list[j].id
		}
		return list[i].seq < list[j].seq
	})
	res := make([]string, 0, len(list))
	for _, f := range list {
		res = append(res, fmt.Sprintf("%s->%s(%s) on_update=%s on_delete=%s", f.from, f.ref, f.to, f.onUp, f.onDel))
	}
	// 外键声明顺序不是语义：签名按文本排序，避免顺序对调被误判为差异
	sort.Strings(res)
	return res, nil
}

// uniqueConstraintSig 用 PRAGMA index_list 中 origin='u' 的索引给出 UNIQUE 约束的列集合。
// SQLite 不区分列级 UNIQUE 与表级 UNIQUE，这里统一按列集合表达。
func uniqueConstraintSig(db *sql.DB, table string) (out []string, err error) {
	defer act.Catch(&err)
	rows := act.Ensure(db.Query("PRAGMA index_list(" + pragmaIdent(table) + ")")).Get[*sql.Rows](0)
	defer rows.Close()
	var names []string
	for rows.Next() {
		var seq, unique, partial int
		var name, origin string
		act.Assert(rows.Scan(&seq, &name, &unique, &origin, &partial))
		if origin == "u" {
			names = append(names, name)
		}
	}
	act.Assert(rows.Err())
	for _, n := range names {
		vs := act.Ensure(indexColumns(db, n))
		cols, hasExpr := vs.Get[[]indexColumn](0), vs.Get[bool](1)
		if hasExpr {
			// 表达式索引的自动索引名带序号（sqlite_autoindex_t_N），两侧序号可能不同，
			// 因此只标记为表达式，不带索引名。
			out = append(out, "expr")
			continue
		}
		colNames := make([]string, 0, len(cols))
		for _, c := range cols {
			colNames = append(colNames, c.name)
		}
		// UNIQUE(a,b) 与 UNIQUE(b,a) 约束的列集合相同，语义等价，须先排序再拼签名。
		sort.Strings(colNames)
		out = append(out, "("+strings.Join(colNames, ",")+")")
	}
	sort.Strings(out)
	return out, nil
}

// generatedColumns 用 PRAGMA table_xinfo 返回生成列及其 hidden 值：2=虚拟生成、3=存储生成。
func generatedColumns(db *sql.DB, table string) (out map[string]int, err error) {
	defer act.Catch(&err)
	rows := act.Ensure(db.Query("PRAGMA table_xinfo(" + pragmaIdent(table) + ")")).Get[*sql.Rows](0)
	defer rows.Close()
	out = map[string]int{}
	for rows.Next() {
		var cid, notnull, pk, hidden int
		var name string
		var typ sql.NullString
		var dflt sql.NullString
		act.Assert(rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk, &hidden))
		if hidden == 2 || hidden == 3 {
			out[name] = hidden
		}
	}
	act.Assert(rows.Err())
	return out, nil
}

// hasAutoIncrementSeq 判断 sqlite_sequence 里是否登记了该表：
// 带 AUTOINCREMENT 的表在插入数据后会出现在该表中。
func hasAutoIncrementSeq(db *sql.DB, table string) bool {
	var name string
	err := db.QueryRow(`SELECT name FROM sqlite_sequence WHERE name=?`, table).Scan(&name)
	return err == nil && name == table
}

// hasAutoIncrement 判断建表语句里是否带 AUTOINCREMENT。
func hasAutoIncrement(ddl string) bool {
	return hasWord(ddl, "AUTOINCREMENT")
}

// tableDef 是建表语句里的一个片段：列定义或表级约束。
type tableDef struct {
	name       string
	tableLevel bool
	kind       string // 表级约束类型：check/unique/foreign key/primary key/constraint
	check      string // CHECK 表达式
	generated  string // 生成列表达式
	storage    string // 生成列存储方式：VIRTUAL/STORED，未声明时为空
}

// generatedSig 组合生成列的表达式与存储方式。存储方式以 PRAGMA table_xinfo 的
// hidden 为准（2=虚拟、3=存储），PRAGMA 拿不到时回退建表语句里的关键字。
func generatedSig(d tableDef, gen map[string]int) string {
	expr := d.generated
	if expr == "" {
		expr = "generated"
	}
	kind := d.storage
	switch gen[d.name] {
	case 2:
		kind = "VIRTUAL"
	case 3:
		kind = "STORED"
	}
	if kind == "" {
		kind = "VIRTUAL" // SQLite 生成列默认虚拟
	}
	return expr + " " + kind
}

// parseTableDefs 粗解析建表语句：切出列定义与表级约束，提取 CHECK 与生成列表达式。
func parseTableDefs(ddl string) (defs []tableDef, err error) {
	defer act.Catch(&err)
	ddl = stripSQLComments(ddl)

	open := strings.Index(ddl, "(")
	if open < 0 {
		return nil, fmt.Errorf("建表语句缺少表体")
	}
	body := act.Ensure(readBalanced(ddl, open)).Get[string](0)
	var out []tableDef
	for _, seg := range splitTopLevel(body) {
		seg = strings.TrimSpace(seg)
		if seg == "" {
			continue
		}
		lower := strings.ToLower(seg)
		d := tableDef{}
		switch {
		case strings.HasPrefix(lower, "constraint"), strings.HasPrefix(lower, "unique"),
			strings.HasPrefix(lower, "check"), strings.HasPrefix(lower, "foreign key"),
			strings.HasPrefix(lower, "primary key"):
			d.tableLevel = true
			d.kind = strings.Fields(lower)[0]
		default:
			d.name = firstIdent(seg)
		}
		if hasWord(seg, "CHECK") {
			d.check = act.Ensure(exprAfter(seg, "CHECK")).Get[string](0)
		}
		expr, storage, ok, e := generatedExpr(seg)
		act.Assert(e)
		if ok {
			d.generated, d.storage = expr, storage
		}
		out = append(out, d)
	}
	return out, nil
}

// exprAfter 取出片段里关键字后紧跟的括号表达式内容（不含外层括号）。
func exprAfter(seg, keyword string) (string, error) {
	idx := wordIndex(seg, keyword)
	if idx < 0 {
		return "", fmt.Errorf("片段中找不到关键字 %s", keyword)
	}
	rest := strings.TrimLeft(seg[idx+len(keyword):], " \t\n")
	if !strings.HasPrefix(rest, "(") {
		return "", fmt.Errorf("关键字 %s 后缺少括号表达式", keyword)
	}
	inner, err := readBalanced(rest, 0)
	if err != nil {
		return "", err
	}
	return normalizeExpr(inner), nil
}

// generatedExpr 提取生成列表达式与存储方式：AS (expr) 或 GENERATED ALWAYS AS (expr)，
// 存储方式取 VIRTUAL/STORED 关键字，未写时为空（SQLite 默认 VIRTUAL）。
func generatedExpr(seg string) (expr, storage string, ok bool, err error) {
	idx := wordIndex(seg, "AS")
	if idx < 0 {
		return "", "", false, nil
	}
	trimmed := strings.TrimLeft(seg[idx+2:], " \t\n")
	if !strings.HasPrefix(trimmed, "(") {
		return "", "", false, nil
	}
	inner, err := readBalanced(trimmed, 0)
	if err != nil {
		return "", "", false, err
	}
	switch {
	case hasWord(seg, "STORED"):
		storage = "STORED"
	case hasWord(seg, "VIRTUAL"):
		storage = "VIRTUAL"
	}
	return normalizeExpr(inner), storage, true, nil
}

// normalizeExpr 归一化表达式文本：剥掉标识符引号、折叠空白、去掉标点两侧空白，
// 并把关键字与标识符折叠为小写（SQLite 对二者大小写不敏感），使同义写法得到同一结果。
// 单引号字符串字面量区分大小写，内容原样保留。
func normalizeExpr(s string) string {
	var b strings.Builder
	pending := false
	prev := byte(0)
	gap := func(next byte) {
		if pending && b.Len() > 0 && !isPunct(prev) && !isPunct(next) {
			b.WriteByte(' ')
		}
		pending = false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch c {
		case '\'', '"', '`':
			end := skipQuoted(s, i, c)
			inner := ""
			if end > i {
				inner = s[i+1 : end]
			}
			if c == '\'' || inner == "" {
				// 字符串字面量必须带引号且区分大小写；空标识符原样保留
				gap(c)
				b.WriteString(s[i : end+1])
				prev = c
			} else {
				low := asciiLower(strings.ReplaceAll(inner, string([]byte{c, c}), string(c)))
				gap(low[0])
				b.WriteString(low)
				prev = low[len(low)-1]
			}
			i = end
		default:
			if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
				pending = true
				continue
			}
			if c >= 'A' && c <= 'Z' {
				c += 'a' - 'A'
			}
			gap(c)
			b.WriteByte(c)
			prev = c
		}
	}
	return b.String()
}

// asciiLower 只折叠 ASCII 字母：SQLite 的标识符大小写不敏感仅限 ASCII，
// 用 strings.ToLower 会连带改动非 ASCII 字符，反而让不同写法归一化到不同结果。
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + ('a' - 'A')
		}
	}
	return string(b)
}

// isPunct 判断是否为可紧贴标识符的标点字符。
func isPunct(c byte) bool {
	return strings.IndexByte("(),=<>!+-*/%", c) >= 0
}

// readBalanced 从 s 的 open 位置（必须是 '('）读出配对括号内的内容。
func readBalanced(s string, open int) (string, error) {
	end, err := balancedEnd(s, open)
	if err != nil {
		return "", err
	}
	return s[open+1 : end], nil
}

// skipQuoted 跳过 s[i] 处的引号字符串，返回结束引号位置。
func skipQuoted(s string, i int, q byte) int {
	for j := i + 1; j < len(s); j++ {
		if s[j] == q {
			if j+1 < len(s) && s[j+1] == q {
				j++
				continue
			}
			return j
		}
	}
	return len(s) - 1
}

// skipBracket 跳过 [ ... ] 形式的标识符，返回 ']' 的位置（缺右括号时返回串尾）。
func skipBracket(s string, i int) int {
	if end := strings.IndexByte(s[i:], ']'); end >= 0 {
		return i + end
	}
	return len(s)
}

// stripSQLComments 剥掉 -- 行注释与 /* */ 块注释。引号内的同类文本属于字面量，
// 不参与剥离；注释里的关键字（CHECK/AS/STORED 等）不能影响建表语句的语义解析。
func stripSQLComments(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\'', '"', '`':
			end := skipQuoted(s, i, c)
			b.WriteString(s[i : end+1])
			i = end
		case '[':
			end := skipBracket(s, i)
			if end >= len(s) {
				b.WriteString(s[i:])
				return b.String()
			}
			b.WriteString(s[i : end+1])
			i = end
		case '-':
			if i+1 < len(s) && s[i+1] == '-' {
				for i < len(s) && s[i] != '\n' {
					i++
				}
				// 保留换行：否则注释两侧的单词会粘成一个
				if i < len(s) {
					b.WriteByte('\n')
				}
				continue
			}
			b.WriteByte(c)
		case '/':
			if i+1 < len(s) && s[i+1] == '*' {
				end := strings.Index(s[i+2:], "*/")
				if end < 0 {
					return b.String()
				}
				b.WriteByte(' ')
				i += end + 3
				continue
			}
			b.WriteByte(c)
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

// splitTopLevel 按顶层逗号切分表体片段。
func splitTopLevel(body string) []string {
	var parts []string
	depth := 0
	start := 0
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '\'':
			i = skipQuoted(body, i, '\'')
			continue
		case '"':
			i = skipQuoted(body, i, '"')
			continue
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				parts = append(parts, body[start:i])
				start = i + 1
			}
		}
	}
	return append(parts, body[start:])
}

// firstIdent 取片段的首个标识符（列名）。
func firstIdent(seg string) string {
	seg = strings.TrimSpace(seg)
	if seg == "" {
		return ""
	}
	if c := seg[0]; c == '"' || c == '`' || c == '[' {
		end := strings.IndexAny(seg[1:], "\"`]")
		if end < 0 {
			return ""
		}
		return seg[1 : 1+end]
	}
	i := 0
	for i < len(seg) && isIdentChar(seg[i]) {
		i++
	}
	return seg[:i]
}

// wordIndex 找独立单词 kw 在 s 中的位置（大小写不敏感），没有则返回 -1。
// 引号（'...' / "..." / `...` / [...]）内的文本不是 SQL 关键字，一律跳过。
func wordIndex(s, kw string) int {
	lower := strings.ToLower(s)
	lkw := strings.ToLower(kw)
	for i := 0; i < len(lower); i++ {
		switch c := lower[i]; c {
		case '\'', '"', '`':
			i = skipQuoted(lower, i, c)
			continue
		case '[':
			i = skipBracket(lower, i)
			continue
		}
		if !strings.HasPrefix(lower[i:], lkw) {
			continue
		}
		if i > 0 && isIdentChar(lower[i-1]) {
			continue
		}
		if i+len(lkw) < len(lower) && isIdentChar(lower[i+len(lkw)]) {
			continue
		}
		return i
	}
	return -1
}

// hasWord 判断 s 里是否有独立单词 kw。
func hasWord(s, kw string) bool { return wordIndex(s, kw) >= 0 }

// isIdentChar 判断是否标识符字符。
func isIdentChar(c byte) bool {
	return c == '_' || c == '$' || (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// indexColumn 是索引键列的结构化描述；表达式列的列名不可得，name 为空。
type indexColumn struct {
	name      string
	collation string
	desc      bool
}

// indexColumns 按索引键列序返回列名、排序规则与升降序。表达式索引只能拿到序号，
// 此时返回 hasExpr=true，由调用方退化为比对定义文本。
func indexColumns(db *sql.DB, index string) (cols []indexColumn, hasExpr bool, err error) {
	rows, err := db.Query("PRAGMA index_xinfo(" + pragmaIdent(index) + ")")
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	type item struct {
		seqno int
		col   indexColumn
		coll  sql.NullString
	}
	var items []item
	for rows.Next() {
		var it item
		var cid, key int
		var name sql.NullString
		if err := rows.Scan(&it.seqno, &cid, &name, &it.col.desc, &it.coll, &key); err != nil {
			return nil, false, err
		}
		if key == 0 {
			continue // 附加列（rowid 或表达式），不属于索引键
		}
		if !name.Valid {
			return nil, true, nil
		}
		it.col.name = name.String
		it.col.collation = it.coll.String
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, false, err
	}
	sort.Slice(items, func(i, j int) bool { return items[i].seqno < items[j].seqno })
	cols = make([]indexColumn, 0, len(items))
	for _, it := range items {
		cols = append(cols, it.col)
	}
	return cols, false, nil
}

// indexWhereClause 从建索引语句中取出部分索引的 WHERE 谓词，无 WHERE 则返回空串。
func indexWhereClause(ddl string) string {
	open := strings.Index(ddl, "(")
	if open < 0 {
		return ""
	}
	end, err := balancedEnd(ddl, open)
	if err != nil {
		return ""
	}
	rest := strings.TrimSpace(ddl[end+1:])
	if !strings.HasPrefix(strings.ToUpper(rest), "WHERE") {
		return ""
	}
	return normalizeExpr(rest[len("WHERE"):])
}

// balancedEnd 返回 s 中 open 处左括号对应的右括号位置。
func balancedEnd(s string, open int) (int, error) {
	if open >= len(s) || s[open] != '(' {
		return -1, fmt.Errorf("位置 %d 不是左括号", open)
	}
	depth := 0
	for i := open; i < len(s); i++ {
		switch s[i] {
		case '\'':
			i = skipQuoted(s, i, '\'')
			continue
		case '"':
			i = skipQuoted(s, i, '"')
			continue
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i, nil
			}
		}
	}
	return -1, fmt.Errorf("括号未闭合")
}
