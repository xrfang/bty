package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// setupRecentEnv 复用 traversal 环境搭建，并为指定 home 路径创建会话。
func setupRecentEnv(t *testing.T) *traversalEnv {
	t.Helper()
	env := setupTraversalEnv(t)
	return env
}

// addRecentSession 插入一个 home 指向 path 的会话（目录由调用方保证存在）。
func addRecentEnvSession(t *testing.T, uid uint64, sidSuffix, path string) string {
	t.Helper()
	sid := fmt.Sprintf("0190d5d0-1234-7000-8000-rec%s", sidSuffix)
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "recent-test")
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`,
		sid, path)
	return sid
}

// setFsRoot 写入 sys.fs_root 配置；val 为 "" 时删除该行（表示未配置）。
func setFsRoot(t *testing.T, val string) {
	t.Helper()
	if val == "" {
		dbop.Exec(cf.DB(), `DELETE FROM config WHERE key='sys.fs_root'`)
		return
	}
	dbop.Exec(cf.DB(), `INSERT OR REPLACE INTO config (key, val, usage, redacted, is_multi)
		VALUES ('sys.fs_root', ?, '', 0, 0)`, val)
}

// doGetRecent 调 GET /api/projects/recent，返回 data 中的 path 列表。
func doGetRecent(t *testing.T, dev string) []string {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/projects/recent", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int `json:"code"`
		Data []struct {
			Path string `json:"path"`
		} `json:"data"`
		Mesg string `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if env.Code != http.StatusOK {
		t.Fatalf("code=%d mesg=%s body=%s", env.Code, env.Mesg, rr.Body.String())
	}
	var paths []string
	for _, it := range env.Data {
		paths = append(paths, it.Path)
	}
	return paths
}

// contains 检查列表中是否含目标路径。
func containsPath(paths []string, p string) bool {
	return slices.Contains(paths, p)
}

// fs_root 未配置时行为不变：范围内外的项目都显示。
func TestRecentProjectsNoFsRoot(t *testing.T) {
	env := setupRecentEnv(t)
	inside := filepath.Join(env.tmp, "proj-inside")
	outside := filepath.Join(env.tmp, "proj-outside")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	addRecentEnvSession(t, env.uid, "a", inside)
	addRecentEnvSession(t, env.uid, "b", outside)
	setFsRoot(t, "")
	paths := doGetRecent(t, env.dev)
	if !containsPath(paths, inside) || !containsPath(paths, outside) {
		t.Fatalf("fs_root 未配置时应全部显示，got %v", paths)
	}
}

// fs_root 配置后：范围内 homedir 显示，范围外剔除。
func TestRecentProjectsFsRootFilter(t *testing.T) {
	env := setupRecentEnv(t)
	allowed := filepath.Join(env.tmp, "allowed")
	inside := filepath.Join(allowed, "proj-in")
	outside := filepath.Join(env.tmp, "proj-out")
	for _, d := range []string{inside, outside} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	addRecentEnvSession(t, env.uid, "a", inside)
	addRecentEnvSession(t, env.uid, "b", outside)
	setFsRoot(t, allowed)
	paths := doGetRecent(t, env.dev)
	if !containsPath(paths, inside) {
		t.Fatalf("范围内项目应显示，got %v", paths)
	}
	if containsPath(paths, outside) {
		t.Fatalf("范围外项目应被剔除，got %v", paths)
	}
}

// fs_root 配置了但目录不存在（解析失败）→ fail-closed 返回空列表。
func TestRecentProjectsFsRootMissing(t *testing.T) {
	env := setupRecentEnv(t)
	inside := filepath.Join(env.tmp, "proj-inside")
	if err := os.MkdirAll(inside, 0755); err != nil {
		t.Fatal(err)
	}
	addRecentEnvSession(t, env.uid, "a", inside)
	setFsRoot(t, filepath.Join(env.tmp, "no-such-dir"))
	if paths := doGetRecent(t, env.dev); len(paths) != 0 {
		t.Fatalf("fs_root 解析失败应返回空列表，got %v", paths)
	}
}
