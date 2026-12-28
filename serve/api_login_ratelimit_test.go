package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"bty/internal"

	"go.xrfang.cn/dbop/v2"
)

// postLogin 以指定来源地址（模拟不同客户端 IP）调用 /api/login，
// 返回 HTTP 状态码与响应 body 中的业务 code。
func postLogin(t *testing.T, remoteAddr, login, passwd string) (httpStatus, bodyCode int) {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/login", nil)
	req.RemoteAddr = remoteAddr
	q := req.URL.Query()
	q.Set("login", login)
	q.Set("passwd", passwd)
	req.URL.RawQuery = q.Encode()
	rr := httptest.NewRecorder()
	deviceMiddleware(http.DefaultServeMux).ServeHTTP(rr, req)
	var env struct {
		Code int `json:"code"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode login response: %v body=%s", err, rr.Body.String())
	}
	return rr.Code, env.Code
}

// TestLoginRateLimited 验证 /api/login 的爆破防护：
//  1. 同一 (login, ip) 每分钟只放行 5 次凭据尝试，第 6 次 429（不再查库）；
//  2. 登录成功即清零计数，避免"已知密码 DoS"（攻击者用正确密码刷满名额，
//     把合法用户挡在 429 之外）。
func TestLoginRateLimited(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18923, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"rluser", internal.HashPassword("right"), 0, "RL")
	LoadLoginCache()

	// loginLimiter 是包级全局限流器，先清掉目标 key 以隔离本次用例与前次运行的残量。
	const (
		ip1 = "192.0.2.10:1234"
		ip2 = "192.0.2.11:1234"
	)
	key1, key2 := loginKey("rluser", "192.0.2.10"), loginKey("rluser", "192.0.2.11")
	loginLimiter.Reset(key1)
	loginLimiter.Reset(key2)
	t.Cleanup(func() {
		loginLimiter.Reset(key1)
		loginLimiter.Reset(key2)
	})

	// 1) 连续 5 次错密码 → 403；第 6 次 → 429。
	for i := 1; i <= 5; i++ {
		if _, code := postLogin(t, ip1, "rluser", "bad"); code != http.StatusForbidden {
			t.Fatalf("第 %d 次错密码: body code=%d, want 403", i, code)
		}
	}
	if _, code := postLogin(t, ip1, "rluser", "bad"); code != http.StatusTooManyRequests {
		t.Fatalf("第 6 次尝试应被限流，body code=%d", code)
	}
	t.Logf("✓ 5 次放行后第 6 次 429")

	// 2) 另一客户端（不同 IP）：4 次错密码后正确登录，计数清零后再错 5 次仍放行。
	for i := 1; i <= 4; i++ {
		if _, code := postLogin(t, ip2, "rluser", "bad"); code != http.StatusForbidden {
			t.Fatalf("重置场景第 %d 次错密码: body code=%d, want 403", i, code)
		}
	}
	if _, code := postLogin(t, ip2, "rluser", "right"); code != 0 && code != http.StatusOK {
		t.Fatalf("正确登录应成功，body code=%d", code)
	}
	for i := 1; i <= 5; i++ {
		if _, code := postLogin(t, ip2, "rluser", "bad"); code != http.StatusForbidden {
			t.Fatalf("重置后第 %d 次错密码: body code=%d, want 403（计数应已清零）", i, code)
		}
	}
	if _, code := postLogin(t, ip2, "rluser", "bad"); code != http.StatusTooManyRequests {
		t.Fatalf("重置后第 6 次尝试应被限流，body code=%d", code)
	}
	t.Logf("✓ 成功登录清零计数后重新累计，第 6 次 429")
}
