package serve

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/goup"
)

// setupRoleEnv 初始化 serve 环境 + 三个用户（管理员/普通/其他）与模型。
func setupRoleEnv(t *testing.T) (adminDev, userDev, otherDev string, uid, uid2 uint64) {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18942, tmp)
	register()
	mkUser := func(login, name string, admin int) (uint64, string) {
		dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, 'x', ?, ?)`,
			login, admin, name)
		row := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE login=?`, login)
		id := row.Uint("id")
		loginCache.Store(id, login)
		return id, bindTestDevice(t, id)
	}
	_, adminDev = mkUser("roleadmin", "管理员", 1)
	uid, userDev = mkUser("roleuser", "普通用户", 0)
	uid2, otherDev = mkUser("roleother", "", 0)
	// 全局可用模型 + 一个停用模型
	dbop.Exec(cf.DB(), `INSERT INTO vendors (name, base_url, api_key, charge_by) VALUES ('vendor-r', 'https://r.example', 'k', 'token')`)
	vrow := dbop.QueryRow(cf.DB(), `SELECT id FROM vendors WHERE name='vendor-r'`)
	dbop.Exec(cf.DB(), `INSERT INTO models (vendor_id, name) VALUES (?, 'model-r')`, vrow.Int("id"))
	dbop.Exec(cf.DB(), `INSERT INTO models (vendor_id, name, is_active) VALUES (?, 'model-off', 0)`, vrow.Int("id"))
	return adminDev, userDev, otherDev, uid, uid2
}

func doRole(t *testing.T, dev, method, path, jsonBody string) (int, *goup.Reply) {
	t.Helper()
	var req *http.Request
	if jsonBody != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(jsonBody))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var r goup.Reply
	if err := json.Unmarshal(rr.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode response: %v\nbody: %s", err, rr.Body.String())
	}
	return rr.Code, &r
}

func roleBody(nickname, vendor, model string) string {
	return `{"nickname":` + `"` + nickname + `"` + `,"description":"desc","model_vendor":"` +
		vendor + `","model_name":"` + model + `","temperature":0.5,"reasoning":"low","prompt":"p"}`
}

func TestChatroomRolesCRUD(t *testing.T) {
	adminDev, userDev, otherDev, _, _ := setupRoleEnv(t)

	// 普通用户新建角色
	code, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("助理", "vendor-r", "model-r"))
	if code != 200 || r.Code != 200 {
		t.Fatalf("create: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	role := r.Data.(map[string]any)["role"].(map[string]any)
	id, _ := role["id"].(string)
	if len(id) != 36 {
		t.Fatalf("id 应为 uuid v4，得到 %q", id)
	}
	if role["mine"] != true || role["owner"] != "普通用户" || role["enabled"] != true {
		t.Fatalf("role 字段异常: %v", role)
	}
	if m, ok := role["model"].(map[string]any); !ok || m["vendor"] != "vendor-r" || m["name"] != "model-r" {
		t.Fatalf("model 字段异常: %v", role["model"])
	}

	// 非管理员第 2 个角色被拒
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("助理2", "vendor-r", "model-r")); r.Code != 400 {
		t.Fatalf("second role should be rejected: code=%d mesg=%s", r.Code, r.Mesg)
	}

	// 管理员可建多个
	for _, n := range []string{"管理1", "管理2"} {
		if _, r := doRole(t, adminDev, "POST", "/api/chatroom-roles", roleBody(n, "vendor-r", "model-r")); r.Code != 200 {
			t.Fatalf("admin create %s: code=%d mesg=%s", n, r.Code, r.Mesg)
		}
	}

	// 列表可见性：管理员看全部 3 个，普通用户只看自己的 1 个，其他用户 0 个
	_, r = doRole(t, adminDev, "GET", "/api/chatroom-roles", "")
	if n := len(r.Data.(map[string]any)["roles"].([]any)); n != 3 {
		t.Fatalf("admin list n=%d", n)
	}
	_, r = doRole(t, userDev, "GET", "/api/chatroom-roles", "")
	if n := len(r.Data.(map[string]any)["roles"].([]any)); n != 1 {
		t.Fatalf("user list n=%d", n)
	}
	_, r = doRole(t, otherDev, "GET", "/api/chatroom-roles", "")
	if n := len(r.Data.(map[string]any)["roles"].([]any)); n != 0 {
		t.Fatalf("other list n=%d", n)
	}

	// 详情：他人不可见（404），管理员可见但 mine=false
	if _, r := doRole(t, otherDev, "GET", "/api/chatroom-roles/"+id, ""); r.Code != 404 {
		t.Fatalf("other get: code=%d", r.Code)
	}
	_, r = doRole(t, adminDev, "GET", "/api/chatroom-roles/"+id, "")
	got := r.Data.(map[string]any)["role"].(map[string]any)
	if r.Code != 200 || got["mine"] != false || got["owner"] != "普通用户" {
		t.Fatalf("admin get: code=%d role=%v", r.Code, got)
	}

	// 写权限：他人与管理员都不可改/启停/删
	for _, dev := range []string{otherDev, adminDev} {
		if _, r := doRole(t, dev, "POST", "/api/chatroom-roles/"+id+"/update", roleBody("改", "vendor-r", "model-r")); r.Code != 403 {
			t.Fatalf("non-owner update: code=%d", r.Code)
		}
		if _, r := doRole(t, dev, "POST", "/api/chatroom-roles/"+id+"/enabled", `{"enabled":false}`); r.Code != 403 {
			t.Fatalf("non-owner enabled: code=%d", r.Code)
		}
		if _, r := doRole(t, dev, "DELETE", "/api/chatroom-roles/"+id, ""); r.Code != 403 {
			t.Fatalf("non-owner delete: code=%d", r.Code)
		}
	}

	// 创建者编辑 / 启停 / 删除
	_, r = doRole(t, userDev, "POST", "/api/chatroom-roles/"+id+"/update", roleBody("助理改", "vendor-r", "model-r"))
	if r.Code != 200 || r.Data.(map[string]any)["role"].(map[string]any)["nickname"] != "助理改" {
		t.Fatalf("owner update: code=%d mesg=%s", r.Code, r.Mesg)
	}
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles/"+id+"/enabled", `{"enabled":false}`); r.Code != 200 {
		t.Fatalf("owner enabled: code=%d", r.Code)
	}
	_, r = doRole(t, userDev, "GET", "/api/chatroom-roles/"+id, "")
	if r.Data.(map[string]any)["role"].(map[string]any)["enabled"] != false {
		t.Fatal("enabled 未更新为 false")
	}
	if _, r := doRole(t, userDev, "DELETE", "/api/chatroom-roles/"+id, ""); r.Code != 200 {
		t.Fatalf("owner delete: code=%d", r.Code)
	}
	if _, r := doRole(t, userDev, "GET", "/api/chatroom-roles/"+id, ""); r.Code != 404 {
		t.Fatalf("deleted role still visible: code=%d", r.Code)
	}
}

func TestChatroomRolesValidation(t *testing.T) {
	_, userDev, _, uid, _ := setupRoleEnv(t)

	// 模型必填 / 不存在 / 停用
	for _, body := range []string{
		`{"nickname":"x","model_vendor":"","model_name":""}`,
		roleBody("x", "vendor-r", "no-such"),
		roleBody("x", "vendor-r", "model-off"),
		`{"nickname":"","model_vendor":"vendor-r","model_name":"model-r"}`,
	} {
		if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles", body); r.Code != 400 {
			t.Fatalf("invalid body %s should be 400, got %d", body, r.Code)
		}
	}

	// 白名单：users.models 限定为另一个模型 id 时，model-r 被拒
	row := dbop.QueryRow(cf.DB(), `SELECT id FROM models WHERE name='model-r'`)
	mid := row.Int("id")
	dbop.Exec(cf.DB(), `UPDATE users SET models=? WHERE id=?`, `[999999]`, uid)
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("x", "vendor-r", "model-r")); r.Code != 400 {
		t.Fatalf("whitelist should reject model-r: code=%d", r.Code)
	}
	dbop.Exec(cf.DB(), `UPDATE users SET models=? WHERE id=?`, `[`+itoa64(mid)+`]`, uid)
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("x", "vendor-r", "model-r")); r.Code != 200 {
		t.Fatalf("whitelist should allow model-r: code=%d mesg=%s", r.Code, r.Mesg)
	}
}

func itoa64(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestChatRoleSync(t *testing.T) {
	adminDev, userDev, _, _, _ := setupRoleEnv(t)

	// 建两个角色（普通用户 1 个 + 管理员 1 个），其中一个停用（停用角色也要同步）
	_, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("甲", "vendor-r", "model-r"))
	id1 := r.Data.(map[string]any)["role"].(map[string]any)["id"].(string)
	_, r = doRole(t, adminDev, "POST", "/api/chatroom-roles", roleBody("乙", "vendor-r", "model-r"))
	id2 := r.Data.(map[string]any)["role"].(map[string]any)["id"].(string)
	doRole(t, adminDev, "POST", "/api/chatroom-roles/"+id2+"/enabled", `{"enabled":false}`)

	var gotMethod, gotPath, gotAuth string
	var gotBody []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		gotMethod, gotPath, gotAuth = req.Method, req.URL.Path, req.Header.Get("Authorization")
		gotBody, _ = io.ReadAll(req.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	saveAgentConfig(cf.DB(), "agent.reg_url", srv.URL)
	saveAgentConfig(cf.DB(), "agent.reg_key", "secret-key")

	syncChatRoles()

	if gotMethod != http.MethodPut || gotPath != "/api/chat/participants/sync" || gotAuth != "Bearer secret-key" {
		t.Fatalf("sync request: method=%s path=%s auth=%s", gotMethod, gotPath, gotAuth)
	}
	var payload struct {
		Participants []struct {
			UUID     string `json:"uuid"`
			Nickname string `json:"nickname"`
		} `json:"participants"`
	}
	if err := json.Unmarshal(gotBody, &payload); err != nil {
		t.Fatalf("decode sync body: %v", err)
	}
	got := map[string]string{}
	for _, p := range payload.Participants {
		got[p.UUID] = p.Nickname
	}
	if len(got) != 2 || got[id1] != "甲" || got[id2] != "乙" {
		t.Fatalf("sync payload 异常: %v", got)
	}

	// 未注册：只记日志不报错，不发起请求
	saveAgentConfig(cf.DB(), "agent.reg_url", "")
	saveAgentConfig(cf.DB(), "agent.reg_key", "")
	gotMethod = ""
	syncChatRoles()
	if gotMethod != "" {
		t.Fatal("未注册时不应发起同步请求")
	}
}

func TestChatroomRolesGatewayUnreachable(t *testing.T) {
	_, userDev, _, _, _ := setupRoleEnv(t)
	// 指向一个不可达地址：CRUD 不依赖 gateway，必须照常成功
	saveAgentConfig(cf.DB(), "agent.reg_url", "http://127.0.0.1:1")
	saveAgentConfig(cf.DB(), "agent.reg_key", "secret-key")

	_, r := doRole(t, userDev, "POST", "/api/chatroom-roles", roleBody("离线", "vendor-r", "model-r"))
	if r.Code != 200 {
		t.Fatalf("create with unreachable gateway: code=%d mesg=%s", r.Code, r.Mesg)
	}
	id := r.Data.(map[string]any)["role"].(map[string]any)["id"].(string)
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles/"+id+"/update", roleBody("离线改", "vendor-r", "model-r")); r.Code != 200 {
		t.Fatalf("update with unreachable gateway: code=%d mesg=%s", r.Code, r.Mesg)
	}
	if _, r := doRole(t, userDev, "POST", "/api/chatroom-roles/"+id+"/enabled", `{"enabled":false}`); r.Code != 200 {
		t.Fatalf("enabled with unreachable gateway: code=%d mesg=%s", r.Code, r.Mesg)
	}
	if _, r := doRole(t, userDev, "DELETE", "/api/chatroom-roles/"+id, ""); r.Code != 200 {
		t.Fatalf("delete with unreachable gateway: code=%d mesg=%s", r.Code, r.Mesg)
	}
	// 同步器本身在不可达时只记日志、不 panic
	syncChatRoles()
}
