package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"bty/internal"

	"go.xrfang.cn/dbop/v2"
)

// loginDevice 走真实 /api/login 端点，返回响应中的 device cookie 值。
// prev 为浏览器已有的 device cookie（首次登录传空串），模拟同一浏览器重新登录。
func loginDevice(t *testing.T, login, passwd, prev string) string {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/login", nil)
	if prev != "" {
		req.AddCookie(&http.Cookie{Name: deviceCookieName(), Value: prev})
	}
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
	if env.Code != 0 && env.Code != 200 {
		t.Fatalf("login %s 失败: code=%d body=%s", login, env.Code, rr.Body.String())
	}
	for _, c := range rr.Result().Cookies() {
		if c.Name == deviceCookieName() {
			return c.Value
		}
	}
	t.Fatalf("login %s 未下发 device cookie", login)
	return ""
}

// TestLoginOverwritesIdentity 验证核心回归：同一浏览器先以 A 登录、再以 B 登录，
// 第二次登录后身份必须是 B（旧设计下 A 的 token 仍可能存活，导致身份沿用）。
func TestLoginOverwritesIdentity(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18921, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", internal.HashPassword("x"), 0, "Alice")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"bob", internal.HashPassword("x"), 0, "Bob")
	LoadLoginCache()

	devA := loginDevice(t, "alice", "x", "")
	devB := loginDevice(t, "bob", "x", devA)

	// 两次登录用的是同一个浏览器 cookie 域：若实现正确，第二次登录会把
	// 同一行的 identity 改写成 bob，device uuid 不变。
	if devA != devB {
		t.Fatalf("同一浏览器两次登录应复用同一 device uuid，得到 %q 与 %q", devA, devB)
	}

	// 该 uuid 现在只能代表 bob。
	uid := uidFromIdentity(deviceIdentity(devB))
	if uid == 0 {
		t.Fatal("device 行不存在或 identity 非法")
	}
	row := dbop.QueryRow(cf.DB(), "SELECT login FROM users WHERE id=?", uid)
	if row == nil || row.Str("login") != "bob" {
		t.Fatalf("身份应改写为 bob，实际 uid=%d login=%q", uid, row.Str("login"))
	}
	t.Logf("✓ 二次登录改写身份：uid=%d login=bob", uid)
}

// TestLoginDoesNotInheritPreviousUser 验证 A 登录后 B 登录，B 的请求不会
// 被当成 A（旧 token 体系下旧 token 未被撤销，身份沿用即由此发生）。
func TestLoginDoesNotInheritPreviousUser(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18922, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", internal.HashPassword("x"), 0, "Alice")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"bob", internal.HashPassword("x"), 0, "Bob")
	LoadLoginCache()

	dev := loginDevice(t, "alice", "x", "")
	// A 的登录态：/api/status 应 200
	req := httptest.NewRequest("GET", "/api/status", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int `json:"code"`
	}
	json.Unmarshal(rr.Body.Bytes(), &env)
	if env.Code != 0 && env.Code != 200 {
		t.Fatalf("A 登录后 /api/status 应成功，code=%d body=%s", env.Code, rr.Body.String())
	}

	// 同一浏览器改登 B
	loginDevice(t, "bob", "x", dev)

	// 现在身份是 B
	req2 := httptest.NewRequest("GET", "/api/user", nil)
	rr2 := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr2, req2, dev)
	var env2 struct {
		Code int `json:"code"`
		Data struct {
			User struct {
				Login string `json:"login"`
			} `json:"user"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr2.Body.Bytes(), &env2); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr2.Body.String())
	}
	if env2.Data.User.Login != "bob" {
		t.Fatalf("改登后应显示 bob，实际 %q (body=%s)", env2.Data.User.Login, rr2.Body.String())
	}
	t.Logf("✓ 改登后身份为 bob，不沿用 alice")
}

// TestLogoutRemovesDeviceRow 验证登出删行：删行后同一 uuid 查不到身份。
func TestLogoutRemovesDeviceRow(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18923, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", internal.HashPassword("x"), 0, "Alice")
	LoadLoginCache()

	dev := loginDevice(t, "alice", "x", "")
	if deviceIdentity(dev) == "" {
		t.Fatal("登录后 device 行应存在")
	}

	req := httptest.NewRequest("GET", "/api/logout", nil)
	req.AddCookie(&http.Cookie{Name: deviceCookieName(), Value: dev})
	rr := httptest.NewRecorder()
	deviceMiddleware(http.DefaultServeMux).ServeHTTP(rr, req)

	if deviceIdentity(dev) != "" {
		t.Fatal("登出后 device 行应被删除")
	}
	// cookie 也应被清掉
	cleared := false
	for _, c := range rr.Result().Cookies() {
		if c.Name == deviceCookieName() && c.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("登出应下发 Max-Age<0 的 device cookie")
	}
	t.Log("✓ 登出：删行 + 清 cookie")
}

// TestLogoutClearsOwnCookieOnly 验证登出只清自己名下的 device cookie：
// 同一浏览器里其他 agent 的 cookie 与 device 行都不受影响。
func TestLogoutClearsOwnCookieOnly(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18930, tmp)
	register()
	selfAgentName = "agent-a"
	defer func() { selfAgentName = "" }()

	devA := bindTestDevice(t, 1)
	devB := bindTestDevice(t, 2)

	req := httptest.NewRequest("GET", "/api/logout", nil)
	req.AddCookie(&http.Cookie{Name: "device_agent-a", Value: devA})
	req.AddCookie(&http.Cookie{Name: "device_agent-b", Value: devB})
	rr := httptest.NewRecorder()
	deviceMiddleware(http.DefaultServeMux).ServeHTTP(rr, req)

	if deviceIdentity(devA) != "" {
		t.Fatal("登出应删除本 agent 的 device 行")
	}
	if deviceIdentity(devB) == "" {
		t.Fatal("登出不应影响其他 agent 的 device 行")
	}
	var clearedOwn, touchedOther bool
	for _, c := range rr.Result().Cookies() {
		switch c.Name {
		case "device_agent-a":
			clearedOwn = clearedOwn || c.MaxAge < 0
		case "device_agent-b":
			touchedOther = true
		}
	}
	if !clearedOwn {
		t.Fatal("登出应下发本 agent 名下 Max-Age<0 的 cookie")
	}
	if touchedOther {
		t.Fatal("登出不应下发别的 agent 的 cookie")
	}
}
