package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	"go.xrfang.cn/openai"
	sqlite3 "modernc.org/sqlite"
	sqlite3lib "modernc.org/sqlite/lib"
)

// handleListVendors GET /api/vendors — 列出供应商
//
// 无 scope 参数（使用场景）：管理员仅全局行（owner_uid=0）；非管理员返回全局 active 行
// （按可见字段裁剪，只读）+ 自己的全部行。每行都带 owner_uid，前端据此区分归属。
// scope=mine（管理场景）：管理员返回全局行；非管理员仅返回自己的全部行，均为完整可编辑视图。
// 管理员没有个人配置，故个人行对其不可见。
func handleListVendors(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	vendors := make(dbop.Records, 0, 8)
	if currentUserIsAdmin(a) {
		rows := dbop.FetchRows(dbop.Query(cf.DB(),
			`SELECT * FROM vendors WHERE owner_uid=0 ORDER BY id`))
		for _, row := range rows {
			out := redactApiKey(row)
			decodeExtraHeadersField(out)
			vendors = append(vendors, out)
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"vendors": vendors})
	}
	if arg.Get[string](a, "scope") == "mine" {
		rows := dbop.FetchRows(dbop.Query(cf.DB(),
			`SELECT * FROM vendors WHERE owner_uid=? ORDER BY id`, currentUserUID(a)))
		for _, row := range rows {
			out := redactApiKey(row)
			decodeExtraHeadersField(out)
			vendors = append(vendors, out)
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"vendors": vendors})
	}
	globals := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT * FROM vendors WHERE owner_uid=0 AND is_active=1 ORDER BY id`))
	for _, row := range globals {
		vendors = append(vendors, stripVendorForUser(row))
	}
	owns := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT * FROM vendors WHERE owner_uid=? ORDER BY id`, currentUserUID(a)))
	for _, row := range owns {
		out := redactApiKey(row)
		decodeExtraHeadersField(out)
		vendors = append(vendors, out)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"vendors": vendors})
}

// parseExtraHeadersJSON 校验 JSON 是合法对象（不接受数组/标量）；空串视为 {}。
// 返回 map 用于校验语义，调用方应自行 json.Marshal 序列化回去（保证存储形式规范）。
func parseExtraHeadersJSON(s string) (map[string]string, error) {
	if s == "" {
		return map[string]string{}, nil
	}
	var m map[string]string
	dec := json.NewDecoder(strings.NewReader(s))
	if err := dec.Decode(&m); err != nil {
		return nil, err
	}
	if dec.More() {
		return nil, errors.New("extra JSON tokens after object")
	}
	return m, nil
}

// decodeExtraHeadersField 把 row["extra_hdr"] 从 JSON 字符串转成 map[string]string；
// 空 / "{}" / 解析失败：写回空 map（前端 fallback）。完整可编辑视图（全局行、用户自己的行）走这条；
// stripVendorForUser 生成的只读视图已剥离 extra_hdr，无需处理。
func decodeExtraHeadersField(row dbop.Record) {
	raw, ok := row["extra_hdr"].(string)
	if !ok || raw == "" || raw == "{}" {
		row["extra_hdr"] = map[string]string{}
		return
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(raw), &m); err != nil || m == nil {
		row["extra_hdr"] = map[string]string{}
		return
	}
	row["extra_hdr"] = m
}

// handleCreateVendor POST /api/vendors — 创建供应商
func handleCreateVendor(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	name := arg.Get[string](a, "name")
	baseURL := arg.Get[string](a, "base_url")
	apiKey := arg.Get[string](a, "api_key")
	chargeBy := arg.Get[string](a, "charge_by")
	ehJSON := arg.Get[string](a, "extra_hdr")
	if ehJSON == "" {
		ehJSON = "{}"
	}
	ehMap, err := parseExtraHeadersJSON(ehJSON)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("extra_hdr 不合法: " + err.Error())
	}
	ehBytes, _ := json.Marshal(ehMap)
	res := dbop.Exec(cf.DB(), `INSERT OR IGNORE INTO vendors (owner_uid,name,base_url,
	    api_key,charge_by,extra_hdr) VALUES (?,?,?,?,?,?)`,
		currentOwnerUID(a), name, baseURL, apiKey, chargeBy, string(ehBytes))
	if dbop.RowsAffected(res) == 0 {
		return hap.Reply(http.StatusConflict).WithHelp("供应商+计费方式已存在")
	}
	return hap.Reply(http.StatusOK).WithData(getVendor(dbop.LastInsertId(res)))
}

// handleGetVendor GET /api/vendors/{id} — 获取单个供应商
//
// 管理员：仅全局行（owner_uid=0）可读。
// 非管理员：全局且启用中的行返回只读子集，自己的行返回完整可编辑视图；
// 其余（他人行、停用的全局行）一律 404，避免通过 id 探测别人的配置。
func handleGetVendor(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	isAdmin := currentUserIsAdmin(a)
	rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT * FROM vendors WHERE id=?`, id))
	if len(rows) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
	}
	row := rows[0]
	owner := row.Int("owner_uid")
	if isAdmin {
		if owner != 0 {
			return hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
		}
		out := redactApiKey(row)
		decodeExtraHeadersField(out)
		return hap.Reply(http.StatusOK).WithData(out)
	}
	if owner == 0 {
		if !row.Bool("is_active") {
			return hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
		}
		return hap.Reply(http.StatusOK).WithData(stripVendorForUser(row))
	}
	if uint64(owner) != currentUserUID(a) {
		return hap.Reply(http.StatusNotFound).WithHelp("供应商（id=%v）不存在", id)
	}
	out := redactApiKey(row)
	decodeExtraHeadersField(out)
	return hap.Reply(http.StatusOK).WithData(out)
}

// handleUpdateVendor POST /api/vendors/{id} — 更新供应商
func handleUpdateVendor(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if id <= 0 {
		return hap.Reply(http.StatusBadRequest).WithHelp("ID非法或没有提供")
	}
	if _, deny := requireOwnedVendor(a, id); deny != nil {
		return deny
	}
	var keys []string
	var vals []any
	if name := arg.Get[string](a, "name"); name != "" {
		keys = append(keys, "name=?")
		vals = append(vals, name)
	}
	if bu := arg.Get[string](a, "base_url"); bu != "" {
		keys = append(keys, "base_url=?")
		vals = append(vals, bu)
	}
	if cb := arg.Get[string](a, "charge_by"); cb != "" {
		keys = append(keys, "charge_by=?")
		vals = append(vals, cb)
	}
	if ak := arg.Get[string](a, "api_key"); ak != "" {
		keys = append(keys, "api_key=?")
		vals = append(vals, ak)
	}
	// extra_hdr 仅在 body 显式提供非空字符串时更新；空串视为"不动此字段"。
	// 空 JSON object `{}` 是合法更新（清空所有自定义 header）。
	if eh := arg.Get[string](a, "extra_hdr"); eh != "" {
		parsed, perr := parseExtraHeadersJSON(eh)
		if perr != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("extra_hdr 不合法: " + perr.Error())
		}
		normalized, _ := json.Marshal(parsed)
		keys = append(keys, "extra_hdr=?")
		vals = append(vals, string(normalized))
	}
	if len(keys) == 0 {
		return hap.Reply(http.StatusOK).WithData(getVendor(id))
	}
	keys = append(keys, "updated=?")
	vals = append(vals, time.Now().Unix())
	vals = append(vals, id)
	cmd := `UPDATE vendors SET ` + strings.Join(keys, ",") + ` WHERE id=?`
	if _, err := cf.DB().Exec(cmd, vals...); err != nil {
		if le, _ := errors.AsType[*sqlite3.Error](err); le != nil &&
			le.Code() == sqlite3lib.SQLITE_CONSTRAINT_UNIQUE {
			return hap.Reply(http.StatusConflict).WithHelp("供应商+计费方式已存在")
		}
		panic(err)
	}
	return hap.Reply(http.StatusOK).WithData(getVendor(id))
}

// handleDeleteVendor DELETE /api/vendors/{id} — 删除供应商（级联删除该供应商下所有 model）
func handleDeleteVendor(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if _, deny := requireOwnedVendor(a, id); deny != nil {
		return deny
	}
	dbop.Exec(cf.DB(), `DELETE FROM vendors WHERE id=?`, id)
	return hap.Reply(http.StatusOK)
}

// handleToggleVendor POST /api/vendors/{id}/toggle — 切换供应商启用状态（不级联 model）
func handleToggleVendor(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	if _, deny := requireOwnedVendor(a, id); deny != nil {
		return deny
	}
	dbop.Exec(cf.DB(), `UPDATE vendors SET is_active=1-is_active, updated=? WHERE id=?`, time.Now().Unix(), id)
	row := cf.DB().QueryRow(`SELECT is_active FROM vendors WHERE id=?`, id)
	var active int
	if !dbop.Scan(row, &active) {
		return hap.Reply(http.StatusNotFound).WithHelp("供应商%d不存在", id)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"id": id, "active": active})
}

// upstreamStatusPrefix 是 openai.ListModels 在非 2xx 时返回的错误前缀（SDK 内部约定）。
const upstreamStatusPrefix = "upstream status "

// handleListVendorModels POST /api/vendors/{id}/models/list — 列出供应商上游暴露的模型
//
// 语义：base_url / api_key 默认从 db 读（id>0，需归属校验）；body 提供的同名字段覆盖之；
// id=0 时 db 不查，必须由 body 提供完整字段。返回上游 /models data 数组；兼任 vendor 连接测试（id=0）。
func handleListVendorModels(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id := arg.Get[int64](a, "id")
	var baseURL, apiKey, vendorName, ehJSON string
	if id > 0 {
		row, deny := requireOwnedVendor(a, id)
		if deny != nil {
			return deny
		}
		baseURL, apiKey = row.Str("base_url"), row.Str("api_key")
		vendorName, ehJSON = row.Str("name"), row.Str("extra_hdr")
	}
	if v := arg.Get[string](a, "base_url"); v != "" {
		baseURL = v
	}
	if v := arg.Get[string](a, "api_key"); v != "" {
		apiKey = v
	}
	model := arg.Get[string](a, "model")
	if baseURL == "" || apiKey == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("base_url 和 api_key 不能为空")
	}

	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	// ListModels 路径无 sid：{session} 替换为空串（机制统一优先于错误归因）。
	opts := vendorClientOpts(vendorName, ehJSON)
	client, err := openai.New(apiKey, baseURL, opts...)
	if err != nil {
		return hap.Reply(http.StatusServiceUnavailable).WithHelp(err.Error())
	}
	models, err := client.ListModels(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return hap.Reply(http.StatusGatewayTimeout).WithHelp("请求超时")
		}
		if msg := err.Error(); strings.HasPrefix(msg, upstreamStatusPrefix) {
			body := strings.TrimPrefix(msg, upstreamStatusPrefix)
			if idx := strings.IndexByte(body, ':'); idx > 0 {
				if status, perr := strconv.Atoi(strings.TrimSpace(body[:idx])); perr == nil {
					body = strings.TrimSpace(body[idx+1:])
					// model 非空且 /models 返回 401/403/404（端点不提供列表或需额外鉴权，如方舟 Plan 端点
					// /models 报 401 但 chat 正常）时降级为 Probe 校验该模型名；真 key 错误仍由 Probe 暴露
					if (status == http.StatusNotFound || status == http.StatusUnauthorized || status == http.StatusForbidden) && model != "" {
						res, pmsg := client.Probe(ctx, model)
						if res == openai.ProbeResultOK {
							return hap.Reply(http.StatusOK).WithHelp("模型 " + model + " 可用（上游不提供模型列表）")
						}
						return probeReply(res, pmsg, model)
					}
					// 上游常返回空响应体（如不支持 /models 端点时 404），空串会被 hap 省略导致前端"未知错误"
					if body == "" {
						body = fmt.Sprintf("上游 API 返回 %d（无响应体）", status)
					}
					return hap.Reply(http.StatusServiceUnavailable).
						WithData(map[string]any{"status": status}).
						WithHelp(body)
				}
			}
			return hap.Reply(http.StatusServiceUnavailable).WithHelp(msg)
		}
		if _, ok := errors.AsType[*json.SyntaxError](err); ok {
			return hap.Reply(http.StatusUnprocessableEntity).WithHelp("上游响应格式异常: " + err.Error())
		}
		if _, ok := errors.AsType[*json.UnmarshalTypeError](err); ok {
			return hap.Reply(http.StatusUnprocessableEntity).WithHelp("上游响应格式异常: " + err.Error())
		}
		return hap.Reply(http.StatusServiceUnavailable).WithHelp(err.Error())
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"models": models})
}

func registerVendors() {
	hap.Register(api.New("/api/vendors").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("scope").WithHelp("scope=mine 时返回管理视图：管理员为全局配置，其他用户仅自己的全部配置；不传为使用视图（全局 active 裁剪 + 个人）"),
		).WithActions(requireLogin, handleListVendors).WithHelp("列出供应商（使用视图：管理员看全局配置，其他用户看全局只读子集 + 自己的全部配置；scope=mine 为管理视图）"),

		handler.POST().WithParams(
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 64).WithHelp("供应商名称必须为1-64个字符"),
			).IsRequired().WithHelp("供应商名称"),
			param.New[string]("base_url").WithCheckers(
				param.TextMatches(`^https?://.+`).WithHelp("Base URL 必须以 http:// 或 https:// 开头"),
			).IsRequired().WithHelp("OpenAI 兼容 API 的 Base URL"),
			param.New[string]("api_key").IsRequired().WithHelp("API Key"),
			param.New[string]("charge_by").WithCheckers(
				param.ValueIsOneOf("token", "quota").WithHelp("计费方式必须是 token 或 quota"),
			).IsRequired().WithHelp("计费方式"),
			param.New[string]("extra_hdr").WithHelp("自定义 HTTP header，map[string]string 的 JSON 序列化；不传则默认 {}"),
		).WithActions(requireLogin, handleCreateVendor).WithHelp("创建供应商（管理员创建全局配置，其他用户创建自己的）"),
	))

	hap.Register(api.New("/api/vendors/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("供应商 ID"),
		).WithActions(requireLogin, handleGetVendor).WithHelp("获取单个供应商（非管理员可读全局 active 行或自己的任意状态行）"),

		handler.POST().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("供应商 ID"),
			param.New[string]("name").WithCheckers(
				param.CharLengthBetween(1, 64).WithHelp("供应商名称必须为1-64个字符"),
			).WithHelp("供应商名称（可选）"),
			param.New[string]("base_url").WithCheckers(
				param.TextMatches(`^https?://.+`).WithHelp("Base URL 必须以 http:// 或 https:// 开头"),
			).WithHelp("Base URL（可选）"),
			param.New[string]("api_key").WithCheckers(
				param.CharLengthAtLeast(8).WithHelp("API Key 长度至少 8 个字符"),
			).WithHelp("API Key（留空或缺失表示不修改）"),
			param.New[string]("charge_by").WithCheckers(
				param.ValueIsOneOf("token", "quota").WithHelp("计费方式必须是 token 或 quota"),
			).WithHelp("计费方式（可选）"),
			param.New[string]("extra_hdr").WithHelp("自定义 HTTP header，map[string]string 的 JSON 序列化；不传则不动此字段"),
		).WithActions(requireLogin, handleUpdateVendor).WithHelp("更新供应商（仅能操作自己的供应商）"),

		handler.DELETE().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("供应商 ID"),
		).WithActions(requireLogin, handleDeleteVendor).WithHelp("删除供应商（级联删除该供应商下所有 model；仅能操作自己的供应商）"),
	))

	hap.Register(api.New("/api/vendors/{id}/toggle").WithHandlers(
		handler.POST().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("供应商 ID"),
		).WithActions(requireLogin, handleToggleVendor).WithHelp("切换供应商启用状态（仅能操作自己的供应商）"),
	))
	hap.Register(api.New("/api/vendors/{id}/models/list").WithHandlers(
		handler.POST().WithParams(
			param.New[int64]("id").IsRequired().WithHelp("供应商 ID（0=测试模式，body 必须传 base_url + api_key）"),
			param.New[string]("base_url").WithHelp("Base URL（覆盖 db 值；id=0 时必填）"),
			param.New[string]("api_key").WithHelp("API Key（覆盖 db 值；id=0 时必填）"),
			param.New[string]("model").WithHelp("可选模型名：提供时 /models 404 会降级探测 chat/completions 验证该模型；vendor 页不传、model 页传"),
		).WithActions(requireLogin, handleListVendorModels).WithHelp("列出供应商上游暴露的模型，供前端 datalist 用；id=0 时兼任 vendor 连接测试"),
	))

}
