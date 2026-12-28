package serve

import (
	"net/http"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// redactApiKey 把 api_key 脱敏后返回 row 的副本（调用 redactKeyPreview 生成预览串）。
func redactApiKey(row dbop.Record) dbop.Record {
	row["api_key"] = redactKeyPreview(row.Str("api_key"))
	return row
}

// getVendor 读取并脱敏单条 vendor。
func getVendor(id int64) dbop.Record {
	rows := dbop.Query(cf.DB(), `SELECT * FROM vendors WHERE id=?`, id)
	rec := dbop.FetchRows(rows)
	r := redactApiKey(rec[0])
	decodeExtraHeadersField(r)
	return r
}

// currentUserUID 返回当前请求用户 id（requireLogin / requireAdmin 写入 arg context 的 uid）。
func currentUserUID(a *arg.Args) uint64 {
	return arg.GetContext[uint64](a, "uid")
}

// currentOwnerUID 返回新建 vendor 行应写入的 owner_uid：管理员写全局（0），其他用户写自己。
func currentOwnerUID(a *arg.Args) int64 {
	if currentUserIsAdmin(a) {
		return 0
	}
	return int64(currentUserUID(a))
}

// currentUserIsAdmin 返回当前请求用户是否为管理员。
// 读接口用它决定返回哪种视图，写接口经 requireOwnedVendor / currentOwnerUID 复用它。
// 查不到用户视为非管理员（fail-safe：宁可少给数据）。
func currentUserIsAdmin(a *arg.Args) bool {
	u := getUserByID(currentUserUID(a))
	return u != nil && u.Bool("admin")
}

// vendorVisibleTo 判断 vendor 行的归属对当前用户是否可见：
// 全局行（owner_uid=0）所有人可见；个人行只对所有者本人可见，
// 管理员只看全局配置，故个人行对其不可见。
func vendorVisibleTo(uid uint64, isAdmin bool, ownerUID int64) bool {
	if ownerUID == 0 {
		return true
	}
	return !isAdmin && uint64(ownerUID) == uid
}

// requireOwnedVendor 读取 vendor 行并校验写权限：管理员只能操作全局行，
// 非管理员只能操作自己的行，全局行对其只读。
// 第二个返回值非 nil 时调用方应直接把它作为响应返回。
func requireOwnedVendor(a *arg.Args, id int64) (dbop.Record, any) {
	rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT * FROM vendors WHERE id=?`, id))
	if len(rows) == 0 {
		return nil, hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
	}
	row := rows[0]
	owner := row.Int("owner_uid")
	if currentUserIsAdmin(a) {
		// 管理员的可见集里没有个人行，越界访问与不存在等价。
		if owner != 0 {
			return nil, hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
		}
		return row, nil
	}
	if owner == 0 {
		return nil, hap.Reply(http.StatusForbidden).WithHelp("全局供应商配置只读，请创建自己的供应商")
	}
	if uint64(owner) != currentUserUID(a) {
		return nil, hap.Reply(http.StatusForbidden).WithHelp("只能操作自己的供应商配置")
	}
	return row, nil
}

// stripVendorForUser 返回非管理员用户可见的 vendor 字段子集。
//
// 输入是数据库原始行；本函数不脱敏 api_key——非管理员路径下整列直接丢弃，连
// redactApiKey 之后的 "abcde***x" 这种占位串也不暴露。
//
// 保留字段语义：
//   - id/name     : 前端 chat composer 用 vendor.id 关联、用 vendor.name 显示 "vendor / model"
//   - charge_by   : 前端 chat composer 用它决定 CoinIcon / ClockIcon
//   - owner_uid   : 前端设置页用它区分"我的配置"与"全局配置"（0=全局，只读）
//   - is_active   : 前端 listVendors 视图统一按 is_active='1' 过滤，非管理员路径虽然 SQL 已保证 =1，
//     但仍需保留该字段，避免客户端过滤时把数据全部丢弃。
func stripVendorForUser(r dbop.Record) dbop.Record {
	return dbop.Record{
		"id":        r["id"],
		"name":      r["name"],
		"charge_by": r["charge_by"],
		"owner_uid": r["owner_uid"],
		"is_active": r["is_active"],
	}
}
