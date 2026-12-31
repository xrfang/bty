package gateway

import (
	"encoding/json"
	"net/http"
	"testing"
)

// TestChatBootstrap 验证 /api/chat/bootstrap：Bearer 鉴权、返回端点清单与身份、无/错 key 401。
func TestChatBootstrap(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "secret-key-A")

	// 无 Bearer → 401
	if r := e.req(http.MethodGet, "/api/chat/bootstrap", nil, "", ""); r.Code != http.StatusUnauthorized {
		t.Fatalf("无 Bearer 应 401，实际 %d", r.Code)
	}
	// 错误 Bearer → 401
	if r := e.req(http.MethodGet, "/api/chat/bootstrap", nil, "", "bad-key"); r.Code != http.StatusUnauthorized {
		t.Fatalf("错误 Bearer 应 401，实际 %d", r.Code)
	}

	// 有效 Bearer → 200，返回使用说明
	resp := e.req(http.MethodGet, "/api/chat/bootstrap", nil, "", "secret-key-A")
	if resp.Code != http.StatusOK {
		t.Fatalf("有效 Bearer 应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var data struct {
		Name string `json:"name"`
		Auth struct {
			Type   string `json:"type"`
			Header string `json:"header"`
		} `json:"auth"`
		Identity struct {
			Agent           string `json:"agent"`
			ParticipantUUID string `json:"participant_uuid"`
		} `json:"identity"`
		Endpoints []struct {
			Method string `json:"method"`
			Path   string `json:"path"`
		} `json:"endpoints"`
		Workflow []string       `json:"workflow"`
		Errors   map[string]any `json:"errors"`
		Notes    []string       `json:"notes"`
	}
	if err := json.Unmarshal(resp.Data, &data); err != nil {
		t.Fatalf("解析 bootstrap 响应失败: %v; data=%s", err, resp.Data)
	}
	if data.Auth.Type != "bearer" || data.Auth.Header == "" {
		t.Fatalf("auth 字段不符: %+v", data.Auth)
	}
	if data.Identity.Agent != "agentA" || data.Identity.ParticipantUUID == "" {
		t.Fatalf("identity 字段不符（应回显 agent 名与自动登记的参与者 uuid）: %+v", data.Identity)
	}
	if len(data.Workflow) == 0 || len(data.Notes) == 0 || len(data.Errors) == 0 {
		t.Fatalf("workflow/notes/errors 不应为空: %+v", data)
	}
	// 端点清单应包含核心 chat 端点（从 hap 注册表自动汇总）。
	want := map[string]bool{
		"GET /api/chat/me":        false,
		"GET /api/chat/channels":  false,
		"GET /api/chat/wait":      false,
		"GET /api/chat/bootstrap": false,
	}
	for _, ep := range data.Endpoints {
		key := ep.Method + " " + ep.Path
		if _, ok := want[key]; ok {
			want[key] = true
		}
	}
	for k, seen := range want {
		if !seen {
			t.Fatalf("端点清单缺少 %q: %+v", k, data.Endpoints)
		}
	}
}
