package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
)

// TestSystemHealth 联调验证「系统状态」接口（prepare 自检的 Web 入口）：
// 报告形状与 CLI --json 一致（items 覆盖 prepStepKeys）、鉴权（GET 需登录、
// fix 需 admin）、以及 fix 的两类语义错误（未知步骤 / 不可自动修复）。
func TestSystemHealth(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()
	hap.WithPanicLogger(func(mesg string, trace []string) {
		t.Logf("PANIC: %s\nTRACE:\n%s", mesg, trace)
	})

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"admin", "x", 1, "Admin")
	adminDev := bindTestDevice(t, mustUserID(t, "admin"))
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", "x", 0, "Alice")
	aliceDev := bindTestDevice(t, mustUserID(t, "alice"))

	// call 发请求并返回 (body.code, data)；dev 为 device uuid，body 为 JSON。
	call := func(method, path, dev string, body map[string]any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		var env struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		return env.Code, env.Data
	}

	// ---------- GET：报告形状与 CLI --json 同结构 ----------
	code, data := call("GET", "/api/system/health", adminDev, nil)
	if code != 200 {
		t.Fatalf("自检报告应成功，got code=%d", code)
	}
	items, _ := data["items"].([]any)
	if len(items) != len(prepStepKeys) {
		t.Fatalf("items 应覆盖全部 %d 个步骤，got %d: %v", len(prepStepKeys), len(items), items)
	}
	for _, it := range items {
		m, ok := it.(map[string]any)
		if !ok {
			t.Fatalf("item 形状异常: %v", it)
		}
		for _, k := range []string{"key", "status", "detail", "fixable"} {
			if _, has := m[k]; !has {
				t.Errorf("item 缺字段 %q: %v", k, m)
			}
		}
	}
	summary, _ := data["summary"].(map[string]any)
	if summary == nil {
		t.Fatalf("缺 summary: %v", data)
	}
	if got := int(summary["total"].(float64)); got != len(prepStepKeys) {
		t.Errorf("summary.total=%d，应为 %d", got, len(prepStepKeys))
	}
	if _, has := summary["needs_action"]; !has {
		t.Errorf("summary 缺 needs_action: %v", summary)
	}

	// 缓存路径：不带 refresh 再取一次应仍成功（读缓存，不重探）
	if code, _ := call("GET", "/api/system/health", adminDev, nil); code != 200 {
		t.Errorf("读缓存的自检报告应成功，got code=%d", code)
	}
	// 强制重探
	if code, _ := call("GET", "/api/system/health?refresh=1", adminDev, nil); code != 200 {
		t.Errorf("?refresh=1 重探应成功，got code=%d", code)
	}

	// ---------- 鉴权 ----------
	if code, _ := call("GET", "/api/system/health", "", nil); code != 401 {
		t.Errorf("未登录读自检报告应 401，got %d", code)
	}
	if code, _ := call("GET", "/api/system/health", aliceDev, nil); code != 200 {
		t.Errorf("普通用户读自检报告应 200，got %d", code)
	}
	// 修复需 admin（与 requireAdmin 现有行为一致：403）
	if code, _ := call("POST", "/api/system/health/fix", aliceDev, map[string]any{"key": "sandbox"}); code != 403 {
		t.Errorf("普通用户调修复应 403，got %d", code)
	}
	if code, _ := call("POST", "/api/system/health/fix", "", map[string]any{"key": "sandbox"}); code != 401 {
		t.Errorf("未登录调修复应 401，got %d", code)
	}

	// ---------- fix 错误语义 ----------
	if code, _ := call("POST", "/api/system/health/fix", adminDev, map[string]any{"key": "nope"}); code != 400 {
		t.Errorf("未知步骤应 400，got %d", code)
	}
	// sandbox 项没有自动修复能力（无 fix 动作）→ 400
	if code, _ := call("POST", "/api/system/health/fix", adminDev, map[string]any{"key": "sandbox"}); code != 400 {
		t.Errorf("不可自动修复的步骤应 400，got %d", code)
	}
}
