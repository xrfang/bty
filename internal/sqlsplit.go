package internal

import "strings"

// splitSQL 按完整语句边界切分 DDL 文本，保留每条语句的结尾分号。
// 不能用 strings.Split(sql, ";")：触发器体内、字符串内、注释内都会出现分号，
// 按裸分号切会把一条语句切成几条不可执行片段。
func splitSQL(sql string) []string {
	var out []string
	runes := []rune(sql)
	start := 0
	for i := range runes {
		if runes[i] == ';' && isComplete(string(runes[start:i+1])) {
			seg := strings.TrimRight(string(runes[start:i+1]), " \t\n\r\f\v")
			// 丢弃仅含分号或纯注释的空片段
			body := strings.TrimRight(seg, ";")
			if strings.TrimSpace(body) == "" || onlySpaceOrComment([]rune(body)) {
				start = i + 1
				continue
			}
			out = append(out, seg)
			start = i + 1
		}
	}
	if tail := string(runes[start:]); strings.TrimSpace(tail) != "" &&
		!onlySpaceOrComment([]rune(tail)) {
		out = append(out, strings.TrimSpace(tail))
	}
	return out
}

// isComplete 纯 Go 移植 SQLite 的 sqlite3_complete()：判断文本是否以完整语句结尾。
// 需要区分注释、字符串、标识符与 CREATE TRIGGER ... BEGIN ... END 体内的分号。
func isComplete(sql string) bool {
	runes := []rune(sql)
	n := len(runes)
	if n == 0 {
		return false
	}
	i := 0
	inTrigger := false // 处于 CREATE TRIGGER ... BEGIN ... END 体内
	for i < n {
		switch c := runes[i]; c {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			i++
		case '-':
			if i+1 < n && runes[i+1] == '-' { // 行注释，吞到行尾
				for i < n && runes[i] != '\n' {
					i++
				}
			} else {
				return false
			}
		case '/':
			if i+1 < n && runes[i+1] == '*' { // 块注释
				i += 2
				for i+1 < n && !(runes[i] == '*' && runes[i+1] == '/') {
					i++
				}
				if i+1 >= n {
					return false
				}
				i += 2
			} else {
				return false
			}
		case ';':
			i++
			if !inTrigger {
				// 语句已完整，后面若只剩空白/注释仍算完整
				return onlySpaceOrComment(runes[i:])
			}
		case '\'', '"', '`':
			// 单引号字符串 / 双引号与反引号标识符，成对引号即闭合
			i++
			for i < n {
				if runes[i] == c {
					i++
					break
				}
				i++
			}
			if i >= n {
				return false
			}
		case '[':
			i++
			for i < n && runes[i] != ']' {
				i++
			}
			if i >= n {
				return false
			}
			i++
		default:
			// 识别 CREATE TRIGGER 关键字，进入触发器等待 BEGIN...END 状态
			if !inTrigger && matchKeyword(runes[i:], "CREATE") {
				if k := findKeyword(runes[i:], "TRIGGER"); k > 0 {
					inTrigger = true
				}
			}
			i++
		}
	}
	return false
}

// onlySpaceOrComment 判断剩余文本是否只含空白或注释
func onlySpaceOrComment(rs []rune) bool {
	i := 0
	for i < len(rs) {
		switch c := rs[i]; c {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			i++
		case '-':
			if i+1 < len(rs) && rs[i+1] == '-' {
				for i < len(rs) && rs[i] != '\n' {
					i++
				}
			} else {
				return false
			}
		case '/':
			if i+1 < len(rs) && rs[i+1] == '*' {
				i += 2
				for i+1 < len(rs) && !(rs[i] == '*' && rs[i+1] == '/') {
					i++
				}
				if i+1 >= len(rs) {
					return false
				}
				i += 2
			} else {
				return false
			}
		default:
			return false
		}
	}
	return true
}

// matchKeyword 判断 rs 是否以大小写不敏感的 kw 开头，且后随分隔符或结尾
func matchKeyword(rs []rune, kw string) bool {
	if len(rs) < len(kw) {
		return false
	}
	for j, k := range []rune(kw) {
		if toUpper(rs[j]) != k {
			return false
		}
	}
	return len(rs) == len(kw) || isSep(rs[len(kw)])
}

// findKeyword 在 rs 中查找独立成词的 kw，返回其结束位置偏移；未找到返回 0
func findKeyword(rs []rune, kw string) int {
	for j := 0; j+len(kw) <= len(rs); j++ {
		if j > 0 && isSep(rs[j-1]) && matchKeyword(rs[j:], kw) {
			return j + len(kw)
		}
		if j == 0 && matchKeyword(rs, kw) {
			return len(kw)
		}
	}
	return 0
}

func toUpper(r rune) rune {
	if r >= 'a' && r <= 'z' {
		return r - 32
	}
	return r
}

func isSep(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\f' ||
		r == '\v' || r == '(' || r == ';'
}
