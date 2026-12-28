package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// traversalEnv 组装路径穿越防护测试需要的最小上下文（DB + workDir + 用户/会话/device/loginCache）。
type traversalEnv struct {
	t     *testing.T
	tmp   string
	uid   uint64
	login string
	sid   string
	dev   string
}

func setupTraversalEnv(t *testing.T) *traversalEnv {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18913, tmp)
	register()
	loginCache = sync.Map{}
	const login = "trv-tester"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "TrvTester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login)
	if row == nil {
		t.Fatal("failed to create test user")
	}
	uid := row.Uint("id")
	loginCache.Store(uid, login)
	sid := "0190d5d0-1234-7000-8000-trv0000000001"
	dbop.Exec(cf.DB(),
		`INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "trv-test")
	dev := bindTestDevice(t, uid)
	return &traversalEnv{t: t, tmp: tmp, uid: uid, login: login, sid: sid, dev: dev}
}

// doPost 调 POST /api/paths/{sid}?create=...，返回 (body code, decoded data, raw body)。
// createLeft 为 "" 时不传 create 参数（默认 false），否则按字面拼到 query。
func (e *traversalEnv) doPost(path, createOpt string) (int, map[string]any, string) {
	e.t.Helper()
	q := url.Values{}
	q.Set("path", path)
	q.Set("sid", e.sid)
	if createOpt != "" {
		q.Set("create", createOpt)
	}
	u := fmt.Sprintf("/api/paths/%s?%s", e.sid, q.Encode())
	req := httptest.NewRequest("POST", u, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, e.dev)
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
		Mesg string         `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		e.t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	return env.Code, env.Data, rr.Body.String()
}

// doBrowse 调 GET /api/paths/{sid}?pid=...&dir=...。
func (e *traversalEnv) doBrowse(pid int64, dir string) (int, map[string]any, string) {
	e.t.Helper()
	q := url.Values{}
	if pid != 0 {
		q.Set("pid", fmt.Sprintf("%d", pid))
	}
	if dir != "" {
		q.Set("dir", dir)
	}
	u := fmt.Sprintf("/api/paths/%s?%s", e.sid, q.Encode())
	req := httptest.NewRequest("GET", u, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, e.dev)
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
		Mesg string         `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		e.t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	return env.Code, env.Data, rr.Body.String()
}

// TestBrowsePathPrefixTraversal 缺口 1：dir 含 .. 穿越到 rootPath 之外 → 拒绝。
//
// session_paths 项指向 inside 子目录，dir="../../outside" 想看 outside 目录。
// filepath.Join(inside, ../../outside) = tmp/outside（legal sibling of tmp/user）。
//
// 没有前缀检查时：
//   - canonicalizePath 解析到 real existing outside 目录 → isProhibited 不命中（不是 /usr 等禁目录）
//   - 旧版漏洞：列出 outside 内容
//
// 有前缀检查：fp != canonicalRoot 且 HasPrefix 失败 → 400 路径越界。
func TestBrowsePathPrefixTraversal(t *testing.T) {
	env := setupTraversalEnv(t)
	root := filepath.Join(env.tmp, "user", "inside")
	outside := filepath.Join(env.tmp, "outside")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	canonicalRoot, _ := filepath.EvalSymlinks(root)
	dbop.Exec(cf.DB(),
		`INSERT INTO session_paths (session_id, path) VALUES (?, ?)`,
		env.sid, canonicalRoot)
	pid := dbop.QueryRow(cf.DB(),
		`SELECT id FROM session_paths WHERE session_id=? AND path=?`, env.sid, canonicalRoot).Int("id")
	// only skip if outside 实际就落在 canonicalRoot 子树里（攻击向量不可表达）。
	escaped, _ := filepath.EvalSymlinks(outside)
	if escaped == canonicalRoot ||
		strings.HasPrefix(escaped, canonicalRoot+string(filepath.Separator)) {
		t.Skipf("攻击前提不成立：outside 落在 inside 子树下")
	}
	code, _, body := env.doBrowse(pid, "../../outside")
	if code != http.StatusBadRequest {
		t.Fatalf("dir=../../outside 应被拒绝；code=%d body=%s", code, body)
	}
	if !strings.Contains(body, "路径越界") {
		t.Errorf("错误信息应含 '路径越界'；body=%s", body)
	}
}

// TestBrowsePathSymlinkRootNotKilled 守护 browsePath 规范化 rootPath 的回归：
//
// rootPath 含 symlink 时（如 /tmp/A/user/legit_via_link → /tmp/A/user/legit），
// 浏览 /tmp/A/user/legit/subdir：
//   - 旧版（没有 rootPath 规范化）：fp=/tmp/A/user/legit/subdir，但 fp HasPrefix
//     ("/tmp/A/user/legit_via_link/") 失败，被前缀检查误杀 → 400
//   - 新版：先 canonicalizePath(rootPath) → /tmp/A/user/legit，再做 HasPrefix → 通过
func TestBrowsePathSymlinkRootNotKilled(t *testing.T) {
	env := setupTraversalEnv(t)
	legitDir := filepath.Join(env.tmp, "user", "legit")
	if err := os.MkdirAll(filepath.Join(legitDir, "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	// 加一个真实文件以便 view 模式下列出后能验证 entries 非空
	if err := os.WriteFile(filepath.Join(legitDir, "sub", "marker.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(env.tmp, "user", "legit_via_link")
	if err := os.Symlink(legitDir, link); err != nil {
		t.Fatal(err)
	}
	canonicalLink, _ := filepath.EvalSymlinks(link)
	canonicalLegit, _ := filepath.EvalSymlinks(legitDir)
	if canonicalLink != canonicalLegit {
		t.Fatalf("EvalSymlinks 后 link (%s) 与 legit (%s) 应一致", canonicalLink, canonicalLegit)
	}
	dbop.Exec(cf.DB(),
		`INSERT INTO session_paths (session_id, path) VALUES (?, ?)`,
		env.sid, link) // 故意存 uncanon 路径（模拟 pre-fix 历史数据），验证 fix 能正确 normalize
	pid := dbop.QueryRow(cf.DB(),
		`SELECT id FROM session_paths WHERE session_id=? AND path=?`, env.sid, link).Int("id")
	code, data, body := env.doBrowse(pid, "sub")
	if code != http.StatusOK {
		t.Fatalf("合法 symlinked rootPath + dir=sub 应通过；code=%d body=%s", code, body)
	}
	entries, _ := data["entries"].([]any)
	if len(entries) == 0 {
		t.Errorf("期望有 entries，body=%s", body)
	}
}

// TestHandleAddPathSymlinkToProhibited 缺口 2（合并版）：symlink 路径 addPath 应被拒。
//
// 选用 /proc/self 作为对照目标：real 存在、是目录、被 isProhibited 列入黑名单。
// 子用例：
//  1. create=false：直接 addPath(/tmp/.../link_to_proc) → 400
//     原代码：isProhibited(raw path) 不命中（无 /proc 前缀）；os.Stat 跟随 symlink 读 /proc/self OK；
//     落入 session_paths 的路径解析后是 /proc/self，越权
//  2. create=true：路径 = link_to_proc/leaf，父目录 symlink 解析后落到 /proc/self →
//     ensureCreateBasename 早期 EvalSymlinks(parent)+isProhibited 拦下，
//     返回 400 "父目录指向禁止路径"（不是 MkdirAll EACCES）
func TestHandleAddPathSymlinkToProhibited(t *testing.T) {
	env := setupTraversalEnv(t)
	userDir := filepath.Join(env.tmp, "user")
	if err := os.MkdirAll(userDir, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(userDir, "link_to_proc")
	if err := os.Symlink("/proc/self", link); err != nil {
		t.Skipf("系统不支持 symlink：%v", err)
	}
	// case 1: create=false，直接 addPath symlink 自身
	code, _, body := env.doPost(link, "")
	if code != http.StatusBadRequest {
		t.Errorf("create=false + symlink→/proc/self 应被拒；code=%d body=%s", code, body)
	}
	// case 2: create=true，路径穿过 symlink（ensureCreateBasename 早期 EvalSymlinks 拦下）
	code2, _, body2 := env.doPost(filepath.Join(link, "leaf"), "true")
	if code2 != http.StatusBadRequest {
		t.Errorf("create=true + symlink→/proc/self 应被拒；code=%d body=%s", code2, body2)
	}
	if !strings.Contains(body2, "禁止") {
		t.Errorf("create=true 错误信息应反映禁止语义（'禁止'）；body2=%s", body2)
	}
}

// TestHandleAddPathLegitSymlink 防过度修复：指向非禁止目录的合法 symlink 应被允许，
// 且实际写入 session_paths 的是解析后的物理路径（picker 一致性）。
func TestHandleAddPathLegitSymlink(t *testing.T) {
	env := setupTraversalEnv(t)
	legitDir := filepath.Join(env.tmp, "user", "real")
	if err := os.MkdirAll(legitDir, 0755); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(env.tmp, "user", "link_to_legit")
	if err := os.Symlink(legitDir, link); err != nil {
		t.Fatal(err)
	}
	code, data, body := env.doPost(link, "")
	if code != http.StatusOK {
		t.Fatalf("合法 symlink 应通过；code=%d body=%s", code, body)
	}
	storedPath, _ := data["path"].(string)
	canonicalLegit, _ := filepath.EvalSymlinks(legitDir)
	if storedPath != canonicalLegit {
		t.Errorf("存储路径应规范化为物理路径；got=%q want=%q", storedPath, canonicalLegit)
	}
}
