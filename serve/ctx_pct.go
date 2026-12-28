package serve

import (
	"database/sql"

	"go.xrfang.cn/dbop/v2"
)

// modelKey 标识上下文容量所属的模型（vendor/model 快照对）。
type modelKey struct {
	vendor string
	model  string
}

// modelContextSizes 返回 uid 可见的 (vendor, model) -> context_size 映射。
// 仅收 context_size>0 的行；同名供应商存在个人版时个人版覆盖全局版。
func modelContextSizes(db *sql.DB, uid uint64) map[modelKey]int64 {
	sizes := make(map[modelKey]int64)
	rows := dbop.FetchRows(dbop.Query(db, `SELECT v.name AS vendor, m.name AS model, m.context_size
		FROM models m JOIN vendors v ON v.id=m.vendor_id
		WHERE v.owner_uid IN (0, ?) AND m.context_size > 0
		ORDER BY (v.owner_uid = ?) ASC, v.id`, uid, uid))
	for _, r := range rows {
		sizes[modelKey{r.Str("vendor"), r.Str("model")}] = r.Int("context_size")
	}
	return sizes
}

// sessionCtxPct 计算 session 最后一次请求的上下文占用百分比（0..100）。
// 分子取最后一行 token_usage.prompt_tokens（非累计），分母取该行 vendor/model
// 对应的 models.context_size；无 usage 行、未知模型或 context_size=0 返回 -1。
func sessionCtxPct(db *sql.DB, sid string, sizes map[modelKey]int64) int {
	rec := dbop.QueryRow(db, `SELECT vendor, model, prompt_tokens FROM token_usage
		WHERE session_id=? ORDER BY unix_secs DESC LIMIT 1`, sid)
	if rec == nil {
		return -1
	}
	size := sizes[modelKey{rec.Str("vendor"), rec.Str("model")}]
	if size <= 0 {
		return -1
	}
	pct := min(max(int(float64(rec.Int("prompt_tokens"))*100/float64(size)), 0), 100)
	return pct
}
