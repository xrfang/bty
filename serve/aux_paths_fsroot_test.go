package serve

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fsRootBrowse 用 base/dir 参数调 GET /api/paths/{sid}（doBrowse 不支持 base，切根场景单独封装）。
func fsRootBrowse(t *testing.T, dev, sid string, pid int64, base, dir string) (int, string) {
	t.Helper()
	// pid=0 也必须显式传：服务端用 pid 是否出现在 query 中区分"浏览"与"列抽屉条目"
	q := url.Values{}
	q.Set("pid", fmt.Sprintf("%d", pid))
	if base != "" {
		q.Set("base", base)
	}
	if dir != "" {
		q.Set("dir", dir)
	}
	req := httptest.NewRequest("GET", fmt.Sprintf("/api/paths/%s?%s", sid, q.Encode()), nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	return rr.Code, rr.Body.String()
}

// TestFsRootSentinelExempt fs_root 配置后，uploads//root/history 三个固定哨兵条目仍可浏览
// （它们是服务端派生的产品功能路径，不属于"可授权目录"约束范围）。
func TestFsRootSentinelExempt(t *testing.T) {
	env := setupTraversalEnv(t)
	setFsRoot(t, filepath.Join(env.tmp, "user"))
	t.Cleanup(func() { setFsRoot(t, "") })
	for _, pid := range []int64{uploadsDirPid, rootDirPid, histDirPid} {
		var p string
		switch pid {
		case uploadsDirPid:
			p = uploadsDirPath(env.login, env.sid)
		case rootDirPid:
			p = userHomePath(env.login)
		default:
			p = userDataDir(env.login)
		}
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
		code, body := fsRootBrowse(t, env.dev, env.sid, pid, "", "")
		if code != http.StatusOK {
			t.Errorf("哨兵 pid=%d 应豁免 fs_root 检查；code=%d body=%s", pid, code, body)
		}
	}
}

// TestFsRootBaseOutsideRejected fs_root 配置后，base 切根到范围外仍被拒绝。
func TestFsRootBaseOutsideRejected(t *testing.T) {
	env := setupTraversalEnv(t)
	outside := filepath.Join(env.tmp, "outside")
	if err := os.MkdirAll(outside, 0755); err != nil {
		t.Fatal(err)
	}
	setFsRoot(t, filepath.Join(env.tmp, "user"))
	t.Cleanup(func() { setFsRoot(t, "") })
	code, body := fsRootBrowse(t, env.dev, env.sid, 0, outside, "")
	// HAP 风格：HTTP 200 + body 内 code=400，断言业务错误信息
	if !strings.Contains(body, "路径超出允许的根目录范围") {
		t.Errorf("base 切根到 fs_root 外应被拒绝；code=%d body=%s", code, body)
	}
}

// TestFsRootDirEscapeRejected fs_root 配置后，dir 含 .. 穿越出 fs_root 仍被拒绝。
func TestFsRootDirEscapeRejected(t *testing.T) {
	env := setupTraversalEnv(t)
	inside := filepath.Join(env.tmp, "user", "proj")
	// 越界目标必须真实存在，否则 canonicalizePath 先抛 404"路径不存在"，测不到 fs_root 拒绝
	if err := os.MkdirAll(filepath.Join(env.tmp, "outside"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(inside, 0755); err != nil {
		t.Fatal(err)
	}
	setFsRoot(t, filepath.Join(env.tmp, "user"))
	t.Cleanup(func() { setFsRoot(t, "") })
	code, body := fsRootBrowse(t, env.dev, env.sid, 0, inside, "../../outside")
	if !strings.Contains(body, "路径越界") && !strings.Contains(body, "根目录范围") {
		t.Errorf("dir 越界应被拒绝；code=%d body=%s", code, body)
	}
}
