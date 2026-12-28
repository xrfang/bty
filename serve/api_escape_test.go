package serve

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// clearLoginCacheOnCleanup 清空进程内 uid->login 缓存。
// 本文件的 setupEscapeEnv 会写入 alice 的映射，而 loginCache 是跨测试共享的全局；
// 不清会让后续用例（如 import）用错 login。LoginOf 缓存 miss 时会回查 DB 自愈。
func clearLoginCacheOnCleanup(t *testing.T) {
	t.Cleanup(func() {
		loginCache.Range(func(k, _ any) bool {
			loginCache.Delete(k)
			return true
		})
	})
}

// apiCall 把请求交给带 device 中间件的 handler（等价生产链路的认证环节），
// 返回状态码、原始 data 与完整响应体。
func apiCall(t *testing.T, method, path, body, dev string) (int, json.RawMessage, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int             `json:"code"`
		Mesg string          `json:"mesg"`
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	return env.Code, env.Data, rr.Body.String()
}

// decodeEscapeObject 把 data 解成对象。
func decodeEscapeObject(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var data map[string]any
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &data); err != nil {
			t.Fatalf("decode data: %v raw=%s", err, raw)
		}
	}
	return data
}

// doEscapeGet 调 GET /api/escape（无会话上下文，欢迎页同款）。
func doEscapeGet(t *testing.T, dev string) (int, map[string]any, string) {
	t.Helper()
	code, raw, body := apiCall(t, "GET", "/api/escape", "", dev)
	return code, decodeEscapeObject(t, raw), body
}

// doEscape 调 POST /api/escape；sid 为空表示不带会话（欢迎页触发）。
func doEscape(t *testing.T, action, sid, dev string) (int, map[string]any, string) {
	t.Helper()
	body := `{"action":"` + action + `"}`
	if sid != "" {
		body = `{"action":"` + action + `","session_id":"` + sid + `"}`
	}
	code, raw, respBody := apiCall(t, "POST", "/api/escape", body, dev)
	return code, decodeEscapeObject(t, raw), respBody
}

// mustEscapeGet 断言 GET /api/escape 的 unlocked 值。
func mustEscapeGet(t *testing.T, dev string, want bool) {
	t.Helper()
	code, data, body := doEscapeGet(t, dev)
	if code != http.StatusOK {
		t.Fatalf("读态 code=%d body=%s", code, body)
	}
	if got, ok := data["unlocked"].(bool); !ok || got != want {
		t.Fatalf("读态 unlocked=%v, want %v：%s", data["unlocked"], want, body)
	}
}

// escapeField 从会话列表 / meta / 历史响应里取 escape 字段。
func escapeField(t *testing.T, raw json.RawMessage) string {
	t.Helper()
	obj := decodeEscapeObject(t, raw)
	v, ok := obj["escape"].(string)
	if !ok {
		t.Fatalf("响应缺 escape 字段：%s", raw)
	}
	return v
}

// TestEscapeAPI 覆盖用户级接口的开 / 关锁：GET 与 POST 读同一实态，
// 关锁后三处残留全部消失。
func TestEscapeAPI(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	register()
	dev := bindTestDevice(t, uid)
	sid := "0190d5d0-1234-7000-8000-api000000001"
	addEscapeSession(t, db, uid, sid, time.Now())

	mustEscapeGet(t, dev, false)

	code, data, body := doEscape(t, "unlock", sid, dev)
	if code != http.StatusOK {
		t.Fatalf("unlock code=%d body=%s", code, body)
	}
	if data["unlocked"] != true {
		t.Fatalf("unlock 后应开锁：%s", body)
	}
	if data["key_comment"] != escapeComment(uid) {
		t.Fatalf("key_comment = %v, want %s", data["key_comment"], escapeComment(uid))
	}
	if !escapeVerify(sbx, uid) {
		t.Fatal("unlock 后实态应完好")
	}
	mustEscapeGet(t, dev, true)
	if n := len(escapeAuditRows(t, db, uid)); n != 1 {
		t.Fatalf("unlock 审计行数 = %d, want 1", n)
	}

	code, data, body = doEscape(t, "lock", sid, dev)
	if code != http.StatusOK || data["unlocked"] != false {
		t.Fatalf("lock 失败 code=%d body=%s", code, body)
	}
	if _, err := os.Stat(escapeKeyPath(sbx, uid)); !os.IsNotExist(err) {
		t.Fatal("lock 后沙箱私钥应被删除")
	}
	if escapeAuthHas(escapeComment(uid)) {
		t.Fatal("lock 后宿主公钥行应被删除")
	}
	if n := countEscapeLines(t, escapeSSHConfigPath(sbx), escapeKeyPrefix); n != 0 {
		t.Fatalf("lock 后 config 仍残留 %d 行 IdentityFile", n)
	}
	mustEscapeGet(t, dev, false)
}

// TestEscapeInvalidAction 非法 action 一律 400，且不动实态。
func TestEscapeInvalidAction(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	register()
	dev := bindTestDevice(t, uid)
	sid := "0190d5d0-1234-7000-8000-api000000002"
	addEscapeSession(t, db, uid, sid, time.Now())

	if code, _, body := doEscape(t, "bogus", sid, dev); code != http.StatusBadRequest {
		t.Fatalf("非法 action 应 400，实际 %d body=%s", code, body)
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("非法 action 不应注入钥匙")
	}
}

// TestEscapeForeignSession 传他人会话 ID 一律 404，且不动实态。
func TestEscapeForeignSession(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	register()
	dev := bindTestDevice(t, uid)
	dbop.Exec(db, `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"bob", "", 0, "Bob")
	bobUID := dbop.QueryRow(db, "SELECT id FROM users WHERE login='bob'").Uint("id")
	sidB := "0190d5d0-1234-7000-8000-api00000000b1"
	addEscapeSession(t, db, bobUID, sidB, time.Now())

	for _, action := range []string{"unlock", "lock"} {
		if code, _, body := doEscape(t, action, sidB, dev); code != http.StatusNotFound {
			t.Fatalf("%s 传他人会话应 404，实际 %d body=%s", action, code, body)
		}
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("404 时不应改动本用户实态")
	}
}

// TestEscapeWithoutSession 无会话（欢迎页）也能开 / 关锁，审计 session_id 为空串。
func TestEscapeWithoutSession(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	register()
	dev := bindTestDevice(t, uid)

	code, data, body := doEscape(t, "unlock", "", dev)
	if code != http.StatusOK || data["unlocked"] != true {
		t.Fatalf("无会话 unlock 失败 code=%d body=%s", code, body)
	}
	if !escapeVerify(sbx, uid) {
		t.Fatal("无会话 unlock 后实态应完好")
	}
	mustEscapeGet(t, dev, true)
	rows := escapeAuditRows(t, db, uid)
	if len(rows) != 1 || rows[0].SessionID != "" || rows[0].Action != "unlock" {
		t.Fatalf("无会话 unlock 审计行 = %+v", rows)
	}

	code, data, body = doEscape(t, "lock", "", dev)
	if code != http.StatusOK || data["unlocked"] != false {
		t.Fatalf("无会话 lock 失败 code=%d body=%s", code, body)
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("无会话 lock 后实态应为关")
	}
	rows = escapeAuditRows(t, db, uid)
	if len(rows) != 2 || rows[1].SessionID != "" || rows[1].Action != "lock" {
		t.Fatalf("无会话 lock 审计行 = %+v", rows)
	}
}

// TestEscapeSharedAcrossSessions 钥匙按用户唯一：会话 A 上锁的操作，会话 B 的读态、
// 会话列表、meta、历史里的 escape 字段同步为开；从 B 关锁后各处同步为关。
func TestEscapeSharedAcrossSessions(t *testing.T) {
	db, _, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	register()
	dev := bindTestDevice(t, uid)
	sidA := "0190d5d0-1234-7000-8000-api00000000a1"
	sidB := "0190d5d0-1234-7000-8000-api00000000b1"
	addEscapeSession(t, db, uid, sidA, time.Now())
	addEscapeSession(t, db, uid, sidB, time.Now())

	code, data, body := doEscape(t, "unlock", sidA, dev)
	if code != http.StatusOK || data["unlocked"] != true {
		t.Fatalf("会话 A unlock 失败 code=%d body=%s", code, body)
	}

	mustEscapeGet(t, dev, true)

	code, raw, body := apiCall(t, "GET", "/api/sessions", "", dev)
	if code != http.StatusOK {
		t.Fatalf("list code=%d body=%s", code, body)
	}
	var list []map[string]any
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatalf("decode list: %v raw=%s", err, raw)
	}
	if len(list) != 2 {
		t.Fatalf("列表条数 = %d, want 2", len(list))
	}
	for _, s := range list {
		if s["escape"] != "1" {
			t.Fatalf("列表会话 %v 的 escape = %v, want 1", s["id"], s["escape"])
		}
	}

	code, raw, body = apiCall(t, "GET", "/api/sessions/"+sidB+"/meta", "", dev)
	if code != http.StatusOK {
		t.Fatalf("meta code=%d body=%s", code, body)
	}
	if got := escapeField(t, raw); got != "1" {
		t.Fatalf("会话 B meta 的 escape = %q, want 1", got)
	}

	code, raw, body = apiCall(t, "GET", "/api/sessions/"+sidB, "", dev)
	if code != http.StatusOK {
		t.Fatalf("history code=%d body=%s", code, body)
	}
	if got := escapeField(t, raw); got != "1" {
		t.Fatalf("会话 B 历史的 escape = %q, want 1", got)
	}

	if code, data, body = doEscape(t, "lock", sidB, dev); code != http.StatusOK || data["unlocked"] != false {
		t.Fatalf("会话 B lock 失败 code=%d body=%s", code, body)
	}
	mustEscapeGet(t, dev, false)
	code, raw, body = apiCall(t, "GET", "/api/sessions/"+sidA+"/meta", "", dev)
	if code != http.StatusOK || escapeField(t, raw) != "0" {
		t.Fatalf("会话 A meta 的 escape 应随 B 关锁变 0：%s", body)
	}

	rows := escapeAuditRows(t, db, uid)
	if len(rows) != 2 || rows[0].SessionID != sidA || rows[1].SessionID != sidB {
		t.Fatalf("审计会话归属错：%+v", rows)
	}
}
