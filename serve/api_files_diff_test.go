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
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// diffTestEnv 跑 /api/files/{sid}/diff 集成测试需要的所有上下文。
// 不复用 aux_files_test.go 的 initRepo——这里要把 repo 路径塞进 session_paths，
// 是不同 layer。
type diffTestEnv struct {
	t    *testing.T
	repo string // git 仓库根（也是 session_paths.path 指向的目录）
	sid  string
	pid  int64
	uid  uint64
	dev  string
}

// setupDiffEnv 初始化 DB、user、session、device，并在一个新的 temp 目录里
// 建好 git 仓库（init + commit 一个文件）。返回 env 供测试用例操作。
func setupDiffEnv(t *testing.T) *diffTestEnv {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18999, tmp)
	register()

	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"diff-tester", "x", 1, "DiffTester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "diff-tester")
	if row == nil {
		t.Fatal("failed to create test user")
	}
	uid := row.Uint("id")
	dev := bindTestDevice(t, uid)

	sid := "0190d5d0-1234-7000-8000-diff000001"
	dbop.Exec(cf.DB(),
		`INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "diff-test")

	// git 仓库放另一个 temp 目录（不与 workDir 混）
	repo := initRepo(t, t.TempDir(), "foo.txt", "original\n")

	// session_paths 指向 git 仓库根
	dbop.Exec(cf.DB(),
		`INSERT INTO session_paths (session_id, path) VALUES (?, ?)`,
		sid, repo)
	row = dbop.QueryRow(cf.DB(), "SELECT id FROM session_paths WHERE session_id=?", sid)
	pid := row.Int("id")

	return &diffTestEnv{t: t, repo: repo, sid: sid, pid: pid, uid: uid, dev: dev}
}

// doDiff 调 GET /api/files/{sid}/diff 并解码 Reply。
// relpath 必传；staged/base 可变。
func (e *diffTestEnv) doDiff(relpath, staged, base string) (int, map[string]any, string) {
	e.t.Helper()
	q := url.Values{}
	q.Set("pid", fmt.Sprintf("%d", e.pid))
	q.Set("relpath", relpath)
	if staged != "" {
		q.Set("staged", staged)
	}
	if base != "" {
		q.Set("base", base)
	}
	u := fmt.Sprintf("/api/files/%s/diff?%s", e.sid, q.Encode())
	req := httptest.NewRequest("GET", u, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, e.dev)

	// Reply 的 JSON 形态：{"code":N, "data":{...}}
	var envelope struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &envelope); err != nil {
		e.t.Fatalf("decode response: %v\nbody: %s", err, rr.Body.String())
	}
	return envelope.Code, envelope.Data, rr.Body.String()
}

// TestDiffHandler_TwoStageSplit 走真实 HTTP 路由，验证之前那个 bug：
// 当客户端传 staged=false 且不传 base 时，handler 不能再"贴心"地把 base
// 默认成 HEAD——否则 Working tree tab 就会拿到 worktree vs HEAD（包含已暂存）
// 而不是 worktree vs index（只包含未暂存）。
//
// 准备状态：foo.txt 暂存了 "staged-line"，worktree 又多了 "unstaged-line"。
//   - staged=true  → 应只见 staged-line 是 +   （index vs HEAD）
//   - staged=false → 应只见 unstaged-line 是 +  （worktree vs index，正是修复目标）
//   - base=HEAD 强制 → 应两行都是 +            （worktree vs HEAD，保留的"显式能力"）
func TestDiffHandler_TwoStageSplit(t *testing.T) {
	env := setupDiffEnv(t)

	// 在 setupDiffEnv 之后加 staged + worktree 改动
	if err := os.WriteFile(filepath.Join(env.repo, "foo.txt"),
		[]byte("original\nstaged-line\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runShell(t, env.repo, "git", "add", "foo.txt")
	if err := os.WriteFile(filepath.Join(env.repo, "foo.txt"),
		[]byte("original\nstaged-line\nunstaged-line\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		staged    string
		base      string
		wantAdded []string
	}{
		{"staged=true  → index vs HEAD", "true", "", []string{"+staged-line"}},
		{"staged=false（无 base）→ worktree vs index（修复目标）", "false", "", []string{"+unstaged-line"}},
		{"staged=false base=HEAD 显式 → worktree vs HEAD", "false", "HEAD", []string{"+staged-line", "+unstaged-line"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			code, data, body := env.doDiff("foo.txt", tc.staged, tc.base)
			if code != http.StatusOK {
				t.Fatalf("code=%d, body=%s", code, body)
			}
			content, _ := data["content"].(string)
			for _, want := range tc.wantAdded {
				if !strings.Contains(content, want) {
					t.Errorf("expected content to contain %q, got:\n%s", want, content)
				}
			}
			if got := countAdded(content); got != len(tc.wantAdded) {
				t.Errorf("added-line count = %d, want %d\ncontent:\n%s", got, len(tc.wantAdded), content)
			}
		})
	}
}
