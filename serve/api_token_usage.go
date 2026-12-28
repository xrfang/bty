package serve

import (
	"net/http"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// tokenUsageRow 是 token_usage 表中对前端有用的字段子集
type tokenUsageRow struct {
	Vendor           string `json:"vendor"`
	Model            string `json:"model"`
	PromptTokens     int64  `json:"prompt_tokens"`
	CachedTokens     int64  `json:"cached_tokens"`
	CompletionTokens int64  `json:"completion_tokens"`
	ReasoningTokens  int64  `json:"reasoning_tokens"`
	UnixSecs         int64  `json:"unix_secs"`
}

// pricedModel 是词元计费供应商下、带定价的模型条目
type pricedModel struct {
	ID          int64   `json:"id"`
	Vendor      string  `json:"vendor"`
	Model       string  `json:"model"`
	PriceInput  float64 `json:"price_input"`
	PriceCached float64 `json:"price_cached"`
	PriceOutput float64 `json:"price_output"`
}

// tokenUsageResponse 是 GET /api/sessions/{id}/token-usage 的响应
type tokenUsageResponse struct {
	Rows   []tokenUsageRow `json:"rows"`
	Models []pricedModel   `json:"models"`
}

// handleGetTokenUsage GET /api/sessions/{id}/token-usage
//
// 返回该 session 的词元消耗明细 + 可选模型定价列表（按字典序，前端无默认选中）。
// 模型列表仅含 charge_by='token' 的行，不按 is_active 过滤：费用估算是只读对比，禁用模型的价格仍需可选。
func handleGetTokenUsage(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "id")
	// 校验 session 归属
	row := cf.DB().QueryRow("SELECT user_id FROM sessions WHERE id=?", sid)
	var owner uint64
	if !dbop.Scan(row, &owner) || owner != uid {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}

	resp := tokenUsageResponse{
		Rows:   []tokenUsageRow{},
		Models: []pricedModel{},
	}

	// 1) 词元消耗明细
	rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT vendor, model, prompt_tokens,
		cached_tokens, completion_tokens, reasoning_tokens, unix_secs
		FROM token_usage WHERE session_id=? ORDER BY unix_secs`, sid))
	for _, r := range rows {
		resp.Rows = append(resp.Rows, tokenUsageRow{
			Vendor:           r.Str("vendor"),
			Model:            r.Str("model"),
			PromptTokens:     r.Int("prompt_tokens"),
			CachedTokens:     r.Int("cached_tokens"),
			CompletionTokens: r.Int("completion_tokens"),
			ReasoningTokens:  r.Int("reasoning_tokens"),
			UnixSecs:         r.Int("unix_secs"),
		})
	}

	// 2) 词元计费模型列表（含定价），归属过滤同模型列表：管理员只认全局价格，
	// 其他用户看全局 + 本人私有配置，绝不出现他人的价格行。
	ownerCond, ownerArgs := `v.owner_uid=0`, []any{}
	if !currentUserIsAdmin(a) {
		ownerCond, ownerArgs = `v.owner_uid IN (0, ?)`, []any{uid}
	}
	mRows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT m.id, v.name AS vendor, m.name AS model,
		m.price_input, m.price_cached, m.price_output
		FROM models m JOIN vendors v ON v.id=m.vendor_id
		WHERE v.charge_by='token' AND `+ownerCond+`
		ORDER BY v.name, m.name`, ownerArgs...))
	for _, r := range mRows {
		resp.Models = append(resp.Models, pricedModel{
			ID:          r.Int("id"),
			Vendor:      r.Str("vendor"),
			Model:       r.Str("model"),
			PriceInput:  r.Float64("price_input"),
			PriceCached: r.Float64("price_cached"),
			PriceOutput: r.Float64("price_output"),
		})
	}
	return hap.Reply(http.StatusOK).WithData(resp)
}

func registerTokenUsage() {
	hap.Register(api.New("/api/sessions/{id}/token-usage").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleGetTokenUsage).WithHelp("获取会话词元消耗明细"),
	))
}
