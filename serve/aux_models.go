package serve

import (
	"encoding/json"
	"net/http"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// normalizeModelJSON 将数据库返回的 JSON 字符串字段反序列化为 Go 对象，
// 方便前端直接消费。目前仅处理 dialect 列。
func normalizeModelJSON(r dbop.Record) dbop.Record {
	if r == nil {
		return r
	}
	switch v := r["dialect"].(type) {
	case string:
		if v == "" {
			r["dialect"] = nil
			break
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(v), &m); err != nil {
			r["dialect"] = nil
		} else {
			r["dialect"] = m
		}
	case []byte:
		if len(v) == 0 {
			r["dialect"] = nil
			break
		}
		var m map[string]any
		if err := json.Unmarshal(v, &m); err != nil {
			r["dialect"] = nil
		} else {
			r["dialect"] = m
		}
	}
	return r
}

// getModel 读取单条 model 记录，owner_uid 由所属 vendor 派生。
func getModel(id int64) dbop.Record {
	recs := dbop.FetchRows(dbop.Query(cf.DB(),
		modelSelect+` WHERE m.id=?`, id))
	if len(recs) == 0 {
		return nil
	}
	return normalizeModelJSON(recs[0])
}

// requireOwnedModel 校验 model 的写权限：model 归属继承自所属 vendor，
// 管理员只能操作全局 vendor 下的 model，非管理员只能操作自己 vendor 下的 model。
// 第二个返回值非 nil 时调用方应直接把它作为响应返回。
func requireOwnedModel(a *arg.Args, id int64) (dbop.Record, any) {
	rows := dbop.FetchRows(dbop.Query(cf.DB(), modelSelect+` WHERE m.id=?`, id))
	if len(rows) == 0 {
		return nil, hap.Reply(http.StatusNotFound).WithHelp("模型（id=%v）不存在", id)
	}
	row := rows[0]
	owner := row.Int("owner_uid")
	if currentUserIsAdmin(a) {
		// 管理员的可见集里没有个人行，越界访问与不存在等价。
		if owner != 0 {
			return nil, hap.Reply(http.StatusNotFound).WithHelp("模型（id=%v）不存在", id)
		}
		return row, nil
	}
	if owner == 0 {
		return nil, hap.Reply(http.StatusForbidden).WithHelp("全局模型配置只读，请在自己的供应商下创建模型")
	}
	if uint64(owner) != currentUserUID(a) {
		return nil, hap.Reply(http.StatusForbidden).WithHelp("只能操作自己的模型配置")
	}
	return row, nil
}

// stripModelForUser 返回非管理员用户可见的 model 字段子集。
//
// 保留字段语义：
//   - id           : 列表 / 单查主键
//   - vendor_id    : 前端 chat composer 用它按 vendor.id 查 vendor.name / charge_by（join 已在客户端做）
//   - name         : 前端 chat composer 显示 "vendor / model" 里的 model 段
//   - image        : 前端 chat composer 用它决定要不要画 multimodal 徽章
//   - owner_uid    : 归属继承自 vendor（SQL 以 v.owner_uid 作别名取出），
//     前端设置页用它区分"我的配置"与"全局配置"（0=全局，只读）
//   - thinking     : 前端 chat composer 用它决定要不要画 reasoning 徽章
//   - dialect      : 聊天时按模型方言映射 reasoning 参数
//   - context_size : 前端 chat composer / settings 显示上下文窗口大小，0 表示未知
//   - is_active    : 前端 listModels 视图统一按 is_active='1' 过滤，非管理员路径虽然 SQL 已保证 =1，
//     但仍需保留该字段，避免客户端过滤时把数据全部丢弃。
//
// 丢弃：价格三列（内部计费用，前端不需要）/ created / updated。
func stripModelForUser(r dbop.Record) dbop.Record {
	r = normalizeModelJSON(r)
	return dbop.Record{
		"id":           r["id"],
		"vendor_id":    r["vendor_id"],
		"name":         r["name"],
		"image":        r["image"],
		"owner_uid":    r["owner_uid"],
		"thinking":     r["thinking"],
		"dialect":      r["dialect"],
		"context_size": r["context_size"],
		"is_active":    r["is_active"],
	}
}
