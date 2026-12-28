package serve

import (
	"strconv"
	"sync"

	"go.xrfang.cn/dbop/v2"
)

// loginCache 是进程内 uid -> login 缓存。
// 启动时由 LoadLoginCache 全量加载；运行中 miss 时回查 users 表并回填（自愈式缓存）。
// login 在 users 表里 UNIQUE 且不可变、id 为 AUTOINCREMENT 永不复用，缓存项写入后永远正确。
// 用 sync.Map：每个 key 只写一次（启动加载或首次 miss），之后大量并发读。
var loginCache sync.Map

// LoadLoginCache 从 users 表全量加载 uid -> login 映射。
// 在 loadConfig 之后、register 之前调用一次。
func LoadLoginCache() {
	rows := dbop.Query(cf.DB(), `SELECT id, login FROM users`)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		loginCache.Store(r.Uint("id"), r.Str("login"))
		return true
	})
}

// LoginOf 返回 uid 对应的 login。
// 缓存 miss 时回查 users 表并回填缓存；uid 在库中也不存在时 panic
// （token 校验通过的 uid 正常必在 users 表中，除非用户已被删除）。
func LoginOf(uid uint64) string {
	if v, ok := loginCache.Load(uid); ok {
		return v.(string)
	}
	login := dbop.QueryRow(cf.DB(), `SELECT login FROM users WHERE id=?`, uid).Str("login")
	if login == "" {
		panic("login not found for uid: " + strconv.FormatUint(uid, 10))
	}
	loginCache.Store(uid, login)
	return login
}

// isValidLogin 判断字符串是否为合法的 login（纯字母数字下划线，非空）。
// packArchives 扫描目录时用来跳过非 login 目录（如残留的数字 uid 目录）。
func isValidLogin(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			return false
		}
	}
	return true
}
