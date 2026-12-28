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

// redactKeyPreview 返回敏感键值的脱敏预览：前 5 个字符 + "***" + 最后 1 个字符。
// 长度小于 6 时返回 "***"，避免切片 panic；空串也走同一分支。
func redactKeyPreview(key string) string {
	if len(key) < 6 {
		return "***"
	}
	return key[:5] + "***" + key[len(key)-1:]
}

// maskConfigKey 把 config 行转成管理界面可展示形式：
// redacted=1 时 val 返回脱敏预览（不泄露明文），用 configured 标记是否已配置（区分"未配置"与"已配置但脱敏"）。
func maskConfigKey(row dbop.Record) dbop.Record {
	redacted := row.Int("redacted") != 0
	rawVal := row.Str("val")
	configured := rawVal != ""
	out := dbop.Record{
		"key":        row["key"],
		"usage":      row["usage"],
		"redacted":   redacted,
		"configured": configured,
		"is_multi":   row.Int("is_multi") != 0,
		"disabled":   row.Int("disabled") != 0,
	}
	if redacted {
		if configured {
			out["val"] = redactKeyPreview(rawVal)
		} else {
			out["val"] = ""
		}
	} else {
		out["val"] = rawVal
	}
	return out
}

// getConfigKeyRow 读取并脱敏单条界面管理配置行。
func getConfigKeyRow(key string) dbop.Record {
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT key, val, usage, redacted, is_multi, disabled FROM config WHERE key=? AND usage != ''`, key))
	return maskConfigKey(rows[0])
}

// handleListConfigKeys GET /api/config-keys — 列出全部 usage != ” 的配置行（管理界面用）。
func handleListConfigKeys(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT key, val, usage, redacted, is_multi, disabled FROM config WHERE usage != '' ORDER BY key`))
	keys := make([]dbop.Record, 0, len(rows))
	for _, row := range rows {
		keys = append(keys, maskConfigKey(row))
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"keys": keys})
}

// handleSetConfigKey POST /api/config-keys — 更新某行的 val / disabled（仅限 usage != ” 的行）。
// redacted=1 且 val 为空串时视为"不修改"（保留原值），其余情况直接写 val（空串=清空/停用）。
// disabled 仅在请求携带该参数时更新，避免未传参的调用误改禁用状态。
func handleSetConfigKey(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	key := arg.Get[string](a, "key")
	val := arg.Get[string](a, "val")
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT val, redacted FROM config WHERE key=? AND usage != ''`, key))
	if len(rows) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("配置项 %q 不存在或不可编辑", key)
	}
	// 脱敏项留空 = 不修改 val，但 disabled 仍需生效
	skipVal := rows[0].Int("redacted") != 0 && val == ""
	if a.Has("disabled") {
		if skipVal {
			dbop.Exec(cf.DB(), `UPDATE config SET disabled=? WHERE key=?`, arg.Get[bool](a, "disabled"), key)
		} else {
			dbop.Exec(cf.DB(), `UPDATE config SET val=?, disabled=? WHERE key=?`, val, arg.Get[bool](a, "disabled"), key)
		}
	} else if !skipVal {
		dbop.Exec(cf.DB(), `UPDATE config SET val=? WHERE key=?`, val, key)
	}
	return hap.Reply(http.StatusOK).WithData(getConfigKeyRow(key))
}

func registerConfigKeys() {
	hap.Register(api.New("/api/config-keys").WithHandlers(
		handler.GET().WithActions(requireAdmin, handleListConfigKeys).WithHelp(
			"列出全部界面管理配置项（usage != '' 的行），redacted 项脱敏"),
		handler.POST().WithParams(
			param.New[string]("key").IsRequired().WithHelp("配置键名"),
			param.New[string]("val").WithHelp("新键值（脱敏项留空=不修改）"),
			param.New[bool]("disabled").WithHelp("禁用状态（可选，true=禁用）"),
		).WithActions(requireAdmin, handleSetConfigKey).WithHelp("更新配置项键值"),
	))
}
