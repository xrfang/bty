package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// TestUnauthenticatedStatus401 验证未登录请求 /api/status 应返回 body code=401。
// 注意：hap 的业务错误统一为 HTTP 200 + body.code 表达，panic(Reply(401)) 同样如此。
func TestUnauthenticatedStatus401(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18911, tmp)
	register()

	// 建用户 + 绑定 device
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"tokopt", "x", 1, "TokOpt")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "tokopt")
	uid := row.Uint("id")
	dev := bindTestDevice(t, uid)

	// 1) 无 device cookie → 期望 body code=401
	req := httptest.NewRequest("GET", "/api/status", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, "")
	var b1 struct {
		Code int    `json:"code"`
		Mesg string `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &b1); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if b1.Code != http.StatusUnauthorized {
		t.Fatalf("未登录: code=%d mesg=%q, want 401; body=%s", b1.Code, b1.Mesg, rr.Body.String())
	}
	t.Logf("✓ 无 device cookie → body code=401 mesg=%q", b1.Mesg)

	// 2) 带有效 device cookie → 期望 code=0/200 且带 status
	req2 := httptest.NewRequest("GET", "/api/status", nil)
	rr2 := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr2, req2, dev)
	var b2 struct {
		Code int `json:"code"`
		Data struct {
			Status int `json:"status"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &b2); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if b2.Code != 0 && b2.Code != 200 {
		t.Fatalf("已登录: code=%d body=%s", b2.Code, rr2.Body.String())
	}
	t.Logf("✓ 有 device cookie → code=%d, status=%d", b2.Code, b2.Data.Status)
}
