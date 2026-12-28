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

// writableEnv 组装抽屉写权限开关测试的最小上下文（DB + 用户/会话/device/loginCache）。
type writableEnv struct {
	t     *testing.T
	work  string // workDir（botany 数据根）
	root  string // 用户可授权目录所在的临时根（不在 workDir 之下）
	uid   uint64
	login string
	sid   string
	dev   string
}

func setupWritableEnv(t *testing.T) *writableEnv {
	t.Helper()
	work := t.TempDir()
	root := t.TempDir()
	loadConfig(18932, work)
	register()
	loginCache = sync.Map{}
	const login = "writable-tester"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "WritableTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)
	sid := "0190d5d0-1234-7000-8000-wrt0000000001"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "writable-test")
	dev := bindTestDevice(t, uid)
	return &writableEnv{t: t, work: work, root: root, uid: uid, login: login, sid: sid, dev: dev}
}

// doSetWritable 调 POST /api/paths/{sid}/writable，返回 (code, data, raw body)。
func (e *writableEnv) doSetWritable(id int64, writable bool) (int, map[string]any, string) {
	e.t.Helper()
	q := url.Values{}
	q.Set("id", fmt.Sprintf("%d", id))
	q.Set("writable", fmt.Sprintf("%t", writable))
	u := fmt.Sprintf("/api/paths/%s/writable?%s", e.sid, q.Encode())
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

// insertPath 往 session_paths 插一行并返回其 id。
func (e *writableEnv) insertPath(path string, writable, isHome int) int64 {
	e.t.Helper()
	wr, hm := 0, 0
	if writable != 0 {
		wr = 1
	}
	if isHome != 0 {
		hm = 1
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,?,?)`,
		e.sid, path, wr, hm)
	return dbop.QueryRow(cf.DB(), `SELECT id FROM session_paths WHERE session_id=? AND path=?`, e.sid, path).Int("id")
}

func (e *writableEnv) mkdir(path string) {
	e.t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		e.t.Fatal(err)
	}
}

// TestSetPathWritableToggle 验证普通条目开/关写成功，返回条目带 effective_writable。
func TestSetPathWritableToggle(t *testing.T) {
	e := setupWritableEnv(t)
	home := filepath.Join(e.root, "proj")
	extra := filepath.Join(e.root, "extra")
	e.mkdir(home)
	e.mkdir(extra)
	e.insertPath(home, 1, 1)
	id := e.insertPath(extra, 0, 0)

	code, data, body := e.doSetWritable(id, true)
	if code != http.StatusOK {
		t.Fatalf("开写应成功；code=%d body=%s", code, body)
	}
	if data["writable"] != true || data["effective_writable"] != true {
		t.Fatalf("开写后 writable/effective_writable 应为 true；data=%v body=%s", data, body)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT writable FROM session_paths WHERE id=?`, id).Int("writable"); got != 1 {
		t.Fatalf("开写应持久化 writable=1，实际 %d", got)
	}

	code, data, body = e.doSetWritable(id, false)
	if code != http.StatusOK {
		t.Fatalf("关写应成功；code=%d body=%s", code, body)
	}
	if data["writable"] != false || data["effective_writable"] != false {
		t.Fatalf("关写后 writable/effective_writable 应为 false；data=%v body=%s", data, body)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT writable FROM session_paths WHERE id=?`, id).Int("writable"); got != 0 {
		t.Fatalf("关写应持久化 writable=0，实际 %d", got)
	}
}

// TestSetPathWritableHomeRejected 验证 is_home=1（项目目录）关写返回 400。
func TestSetPathWritableHomeRejected(t *testing.T) {
	e := setupWritableEnv(t)
	home := filepath.Join(e.root, "proj")
	e.mkdir(home)
	id := e.insertPath(home, 1, 1)

	code, _, body := e.doSetWritable(id, false)
	if code != http.StatusBadRequest {
		t.Fatalf("项目目录关写应返回 400；code=%d body=%s", code, body)
	}
	if !strings.Contains(body, "项目目录必须可写") {
		t.Errorf("错误信息应含 '项目目录必须可写'；body=%s", body)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT writable FROM session_paths WHERE id=?`, id).Int("writable"); got != 1 {
		t.Fatalf("项目目录 writable 不应被改动，实际 %d", got)
	}
}

// TestSetPathWritableSystemDirRejected 验证会话历史 userDataDir 与 botany 数据根开写被拒。
func TestSetPathWritableSystemDirRejected(t *testing.T) {
	e := setupWritableEnv(t)
	histDir := filepath.Join(e.work, "users", e.login, "history")
	e.mkdir(histDir)
	dataRoot := e.work

	for _, tc := range []struct {
		name string
		path string
	}{
		{"会话历史", histDir},
		{"botany 数据根", dataRoot},
	} {
		t.Run(tc.name, func(t *testing.T) {
			id := e.insertPath(tc.path, 0, 0)
			code, _, body := e.doSetWritable(id, true)
			if code != http.StatusBadRequest {
				t.Fatalf("%s 开写应返回 400；code=%d body=%s", tc.name, code, body)
			}
			if !strings.Contains(body, "不允许设为可写") {
				t.Errorf("错误信息应反映拒绝语义；body=%s", body)
			}
			if got := dbop.QueryRow(cf.DB(), `SELECT writable FROM session_paths WHERE id=?`, id).Int("writable"); got != 0 {
				t.Fatalf("%s 被拒后 writable 应保持 0，实际 %d", tc.name, got)
			}
			dbop.Exec(cf.DB(), `DELETE FROM session_paths WHERE id=?`, id)
		})
	}
}

// TestSetPathWritableEffectiveFromParent 验证父目录可写时子目录 effective_writable=true。
func TestSetPathWritableEffectiveFromParent(t *testing.T) {
	e := setupWritableEnv(t)
	parent := filepath.Join(e.root, "parent")
	child := filepath.Join(parent, "child")
	e.mkdir(child)
	e.insertPath(parent, 1, 0)
	childID := e.insertPath(child, 1, 0)

	code, data, body := e.doSetWritable(childID, false)
	if code != http.StatusOK {
		t.Fatalf("子目录关写应成功；code=%d body=%s", code, body)
	}
	if data["writable"] != false {
		t.Fatalf("子目录自身 writable 应为 false；data=%v", data)
	}
	if data["effective_writable"] != true {
		t.Fatalf("父目录可写时子目录 effective_writable 应为 true；data=%v body=%s", data, body)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT writable FROM session_paths WHERE id=?`, childID).Int("writable"); got != 0 {
		t.Fatalf("子目录关写应持久化 writable=0，实际 %d", got)
	}
}
