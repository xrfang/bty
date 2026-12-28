package serve

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"time"
)

// bindTestDevice 为测试用户建一条 device 行，返回 uuid（作为 cookie 值）。
// 走真实 device 表，与生产链路一致。
func bindTestDevice(t *testing.T, uid uint64) string {
	t.Helper()
	return bindDevice("", identityFromUID(uid))
}

// serveDevice 把请求交给带 device 中间件的 handler（等价生产链路的认证环节）。
// uuid 为空表示不带 device cookie（未登录场景）。
func serveDevice(h http.Handler, rr *httptest.ResponseRecorder, req *http.Request, uuid string) {
	if uuid != "" {
		req.AddCookie(&http.Cookie{Name: deviceCookieName(), Value: uuid})
	}
	deviceMiddleware(h).ServeHTTP(rr, req)
}

// TestNoUUIDRotation 验证 uuid 不轮换：请求不会改写 cookie，原 uuid 继续有效。
func TestNoUUIDRotation(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18924, tmp)
	register()

	dev := bindTestDevice(t, 1)

	var seenCookie string
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(deviceCookieName())
		if err == nil {
			seenCookie = c.Value
		}
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/", nil)
	serveDevice(h, rr, req, dev)

	if seenCookie != dev {
		t.Fatalf("uuid 不应轮换，handler 看到 %q，期望 %q", seenCookie, dev)
	}
	if deviceIdentity(dev) == "" {
		t.Fatal("原 uuid 应仍然指向同一 device 行")
	}
	for _, c := range rr.Result().Cookies() {
		if c.Name == deviceCookieName() {
			t.Fatal("uuid 不轮换，不应下发新 device cookie")
		}
	}
}

// TestDeviceIssuedUsedWritten 验证新建 device 行时写入 issued 与 used。
func TestDeviceIssuedUsedWritten(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18924, tmp)
	register()

	dev := bindTestDevice(t, 1)
	rec := dbop.QueryRow(cf.DB(), `SELECT issued, used FROM device WHERE uuid=?`, dev)
	if rec == nil {
		t.Fatal("device 行应存在")
	}
	if rec.Int("issued") == 0 || rec.Int("used") == 0 {
		t.Fatalf("issued/used 应写入当前时间，实际 issued=%d used=%d",
			rec.Int("issued"), rec.Int("used"))
	}
}

// TestDeviceUsedWindowExpiry 验证过期判定只看服务端 used 滑动窗口：
// used 超过窗口即视为过期，窗口内则刷新 used（携带即刷新）。
func TestDeviceUsedWindowExpiry(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18925, tmp)
	register()

	dev := bindTestDevice(t, 1)
	old := time.Now().Unix() - deviceIdleWindow - 10
	dbop.Exec(cf.DB(), `UPDATE device SET used=? WHERE uuid=?`, old, dev)

	if _, ok := deviceLookup(dev); ok {
		t.Fatal("used 超出滑动窗口应判为过期")
	}
	if deviceIdentity(dev) == "" {
		t.Fatal("过期不应删除行，只是不再视为已授权")
	}

	// 窗口内：可用，且 used 被刷新。
	dbop.Exec(cf.DB(), `UPDATE device SET used=? WHERE uuid=?`, time.Now().Unix()-10, dev)
	identity, ok := deviceLookup(dev)
	if !ok || identity == "" {
		t.Fatalf("窗口内应通过鉴权，identity=%q ok=%v", identity, ok)
	}
	rec := dbop.QueryRow(cf.DB(), `SELECT used FROM device WHERE uuid=?`, dev)
	if rec.Int("used") < time.Now().Unix()-5 {
		t.Fatalf("used 应被刷新为当前时间，实际 %d", rec.Int("used"))
	}
}

// TestDeviceCookieIsPersistent 验证 device cookie 带 Max-Age（持久 cookie），
// 避免浏览器重启丢会话 cookie 导致 401；真实过期由服务端 device 表的
// used 滑动窗口决定，登出时随行删除。
func TestDeviceCookieIsPersistent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18926, tmp)
	register()

	rr := httptest.NewRecorder()
	setDeviceCookie(rr, httptest.NewRequest("GET", "/", nil), "some-uuid")
	var found *http.Cookie
	for _, c := range rr.Result().Cookies() {
		if c.Name == deviceCookieName() {
			found = c
		}
	}
	if found == nil {
		t.Fatal("应下发 device cookie")
	}
	if found.MaxAge <= 0 {
		t.Fatalf("device cookie 应为持久 cookie（Max-Age>0），实际 %d", found.MaxAge)
	}
	if !found.HttpOnly || found.Path != "/" || found.SameSite != http.SameSiteLaxMode {
		t.Fatalf("device cookie 属性不符：%+v", found)
	}
}

// TestGatewayPath401CarriesAgentHeader 验证经 gateway 数据面来的 401
// 带 X-Bty-Agent 头（前端据此跳该 agent 的登录页），直连访问不带。
func TestGatewayPath401CarriesAgentHeader(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18927, tmp)
	register()
	selfAgentName = "agent-x"

	// 经 gateway 路径：未登录 → 401 且带 X-Bty-Agent。
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/user", nil)
	gatewayPathMiddleware(deviceMiddleware(http.DefaultServeMux)).ServeHTTP(rr, req)
	if got := rr.Header().Get("X-Bty-Agent"); got != "agent-x" {
		t.Fatalf("经 gateway 的 401 应带 X-Bty-Agent=agent-x，实际 %q", got)
	}

	// 直连路径：同样 401，但不带该头。
	rr2 := httptest.NewRecorder()
	req2 := httptest.NewRequest("GET", "/api/user", nil)
	deviceMiddleware(http.DefaultServeMux).ServeHTTP(rr2, req2)
	if got := rr2.Header().Get("X-Bty-Agent"); got != "" {
		t.Fatalf("直连 401 不应带 X-Bty-Agent，实际 %q", got)
	}
	selfAgentName = ""
}

// TestGatewayPathUsesOwnDeviceTable 验证经 gateway 数据面来的请求
// 同样查本 agent 的 device 表定身份（cookie 里是 agent 签发的 uuid）。
func TestGatewayPathUsesOwnDeviceTable(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18928, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"gwuser", "x", 0, "GWUser")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "gwuser")
	uid := row.Uint("id")
	dev := bindTestDevice(t, uid)

	var seen uint64
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = uidFromRequest(r)
	})
	rr := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/user", nil)
	req.AddCookie(&http.Cookie{Name: deviceCookieName(), Value: dev})
	gatewayPathMiddleware(deviceMiddleware(h)).ServeHTTP(rr, req)

	if seen != uid {
		t.Fatalf("经 gateway 路径应按本 agent device 表得到 uid=%d，实际 %d", uid, seen)
	}
}

// TestDeviceCookiePerAgentIsolation 验证同一浏览器同时持有多个 agent 的
// device cookie 时，各自只认自己名下那个：不互相覆盖，也不因对方登录被踢。
func TestDeviceCookiePerAgentIsolation(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18929, tmp)
	register()
	defer func() { selfAgentName = "" }()

	devA := bindTestDevice(t, 1)
	devB := bindTestDevice(t, 2)

	// seen 以指定 agent 名跑一遍中间件，返回识别出的 uid（0=未登录）。
	seen := func(agent string, cookies ...*http.Cookie) uint64 {
		selfAgentName = agent
		var uid uint64
		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			uid = uidFromRequest(r)
		})
		req := httptest.NewRequest("GET", "/", nil)
		for _, c := range cookies {
			req.AddCookie(c)
		}
		deviceMiddleware(h).ServeHTTP(httptest.NewRecorder(), req)
		return uid
	}
	ownA := &http.Cookie{Name: "device_agent-a", Value: devA}
	ownB := &http.Cookie{Name: "device_agent-b", Value: devB}

	if got := seen("agent-a", ownA, ownB); got != 1 {
		t.Fatalf("agent-a 应认自己名下 cookie（uid=1），实际 %d", got)
	}
	if got := seen("agent-b", ownA, ownB); got != 2 {
		t.Fatalf("agent-b 应认自己名下 cookie（uid=2），实际 %d", got)
	}
	if got := seen("agent-a", ownB); got != 0 {
		t.Fatalf("agent-a 不应认别的 agent 的 cookie，实际 uid=%d", got)
	}
}
