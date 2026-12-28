package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	"go.xrfang.cn/openai"
)

// vendorClientOpts 按 vendor 配置构建 openai 客户端选项（vendor 标识、extra_hdr、User-Agent），
// 与真实对话链路的请求形态保持一致。
func vendorClientOpts(vendorName, ehJSON string) []openai.ClientOption {
	opts := []openai.ClientOption{}
	if vendorName != "" {
		opts = append(opts, openai.WithVendor(vendorName))
	}
	var eh map[string]string
	if ehJSON != "" && ehJSON != "{}" {
		if json.Unmarshal([]byte(ehJSON), &eh) == nil {
			vars := map[string]string{"session": ""}
			for k, v := range eh {
				opts = append(opts, openai.WithHeader(k, expandHeader(v, vars)))
			}
		}
	}
	if !hasHeaderKey(eh, "User-Agent") {
		opts = append(opts, openai.WithHeader("User-Agent", defaultUserAgent()))
	}
	return opts
}

// probeTimeout 探测单请求超时预算。
const probeTimeout = 10 * time.Second

// diagRawProbe 探测判定失败时的诊断重放：用与 SDK Probe 相同的形态（带 token +
// 探针模型 + 展开后的自定义 header）直接发一次原始 HTTP 请求，把上游原始
// status/body 记入 probe 日志，便于归因非预期判定。
func diagRawProbe(ctx context.Context, baseURL, apiKey, ehJSON string) {
	var eh map[string]string
	if ehJSON != "" && ehJSON != "{}" {
		if json.Unmarshal([]byte(ehJSON), &eh) != nil {
			eh = nil
		}
	}
	body := map[string]any{
		"model": "__openai_probe_nonexistent__",
		"messages": []any{map[string]any{
			"role":    "user",
			"content": "hi",
		}},
	}
	buf, err := json.Marshal(body)
	if err != nil {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/")+"/chat/completions", bytes.NewReader(buf))
	if err != nil {
		probeLog("probe diag: 构造请求失败: {{err}}", "err", err)
		return
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+apiKey)
	for k, v := range eh {
		req.Header.Set(k, expandHeader(v, map[string]string{"session": "diag"}))
	}
	rep, err := http.DefaultClient.Do(req)
	if err != nil {
		probeLog("probe diag: 请求失败: {{err}}", "err", err)
		return
	}
	defer rep.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(rep.Body, 2048))
	probeLog("probe diag: upstream status={{status}} body={{body}}", "status", rep.StatusCode, "body", string(raw))
}

// probeReply 将 openai.Probe 的结果归类为 hap 规范回复：
// OK→200；AuthError→403；InvalidEndpoint/InvalidModel→501；ConnError→503。
// model 非空时 501 归为模型错误，否则归为服务端点错误。
func probeReply(res openai.ProbeResult, msg, model string) any {
	switch res {
	case openai.ProbeResultOK:
		return hap.Reply(http.StatusOK)
	case openai.ProbeResultAuthError:
		return hap.Reply(http.StatusForbidden).WithHelp("APIKEY 无效: " + msg)
	case openai.ProbeResultInvalidModel:
		return hap.Reply(http.StatusNotImplemented).WithHelp("模型 " + model + " 不可用: " + msg)
	case openai.ProbeResultInvalidEndpoint:
		return hap.Reply(http.StatusNotImplemented).WithHelp("服务端点错误: " + msg)
	default:
		return hap.Reply(http.StatusServiceUnavailable).WithHelp("服务端点不可达: " + msg)
	}
}

// handleProbe POST /api/probe — 模型可用性探测。
//
// body: {endpoint, apikey, vendor_id, model（可选）}。凭证二选一：直接传 endpoint+apikey
// （测试连接场景），或传 vendor_id 由服务端从 db 取 base_url/api_key（vendor 的 api_key
// 对外脱敏，前端只能走此路径）；body 显式传的 endpoint/apikey 优先于 db 值。
// 判定：model 为空时 openai.Client.Probe 做三步端点正确性判定（无 token 必 401/403、
// 带 token 探针模型必 400/404 且为 OpenAI 错误信封）；model 非空时单次 chat 探测校验模型名。
// 返回 hap 规范 code：200 可用；400 缺参；403 APIKEY 无效；501 服务端点/模型名错误；503 不可达。
// probe 不读取模型列表：模型列表是模型页自动补全的独立需求（见 /api/vendors/{id}/models/list）。
func handleProbe(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	var baseURL, apiKey, vendorName, ehJSON string
	if vid := arg.Get[int64](a, "vendor_id"); vid > 0 {
		row, deny := requireOwnedVendor(a, vid)
		if deny != nil {
			return deny
		}
		baseURL, apiKey = row.Str("base_url"), row.Str("api_key")
		vendorName, ehJSON = row.Str("name"), row.Str("extra_hdr")
	}
	// 创建模式（无 vendor_id）：前端把表单里配置的自定义 header 原样传来，
	// 保证探测请求形态与保存后的真实链路一致（如 opencode 必须带 session header）。
	if ehJSON == "" {
		if raw := strings.TrimSpace(arg.Get[string](a, "extra_hdr")); raw != "" {
			if _, err := parseExtraHeadersJSON(raw); err != nil {
				return hap.Reply(http.StatusBadRequest).WithHelp("extra_hdr 格式错误: " + err.Error())
			}
			ehJSON = raw
		}
	}
	if v := strings.TrimSpace(arg.Get[string](a, "endpoint")); v != "" {
		baseURL = v
	}
	if v := strings.TrimSpace(arg.Get[string](a, "apikey")); v != "" {
		apiKey = v
	}
	if baseURL == "" || apiKey == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("endpoint/apikey 与 vendor_id 不能同时为空")
	}
	model := strings.TrimSpace(arg.Get[string](a, "model"))
	baseURL = strings.TrimSuffix(strings.TrimRight(baseURL, "/"), "/chat/completions")
	ctx, cancel := context.WithTimeout(r.Context(), probeTimeout)
	defer cancel()
	client, err := openai.New(apiKey, baseURL, vendorClientOpts(vendorName, ehJSON)...)
	if err != nil {
		return hap.Reply(http.StatusServiceUnavailable).WithHelp("服务端点不可达: " + err.Error())
	}
	var res openai.ProbeResult
	var msg string
	if model == "" {
		res, msg = client.Probe(ctx)
	} else {
		res, msg = client.Probe(ctx, model)
	}
	probeLog("probe: endpoint={{ep}} model={{model}} res={{res}} msg={{msg}}", "ep", baseURL, "model", model, "res", res, "msg", msg)
	if res != openai.ProbeResultOK {
		diagRawProbe(ctx, baseURL, apiKey, ehJSON)
	}
	return probeReply(res, msg, model)
}

func registerProbe() {
	hap.Register(api.New("/api/probe").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("endpoint").WithHelp("服务端点 URL（OpenAI 兼容 base_url）；缺省时须由 vendor_id 提供"),
			param.New[string]("apikey").WithHelp("API Key；缺省时须由 vendor_id 提供"),
			param.New[int64]("vendor_id").WithHelp("供应商 ID：从 db 取 base_url/api_key 做探测"),
			param.New[string]("extra_hdr").WithHelp("自定义 HTTP header（JSON 对象，创建模式随表单传入；vendor_id 已提供时忽略）"),
			param.New[string]("model").WithHelp("模型名（可选；为空时仅做端点正确性判定）"),
		).WithActions(requireLogin, handleProbe).WithHelp("模型可用性探测（供应商测试连接/模型名校验）"),
	))
}
