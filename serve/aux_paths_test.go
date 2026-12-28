package serve

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// initGitRepo 在 dir 下创建一个空 git 仓库（带一次空 commit 作为 HEAD）。
// 同时设置 user.email/user.name + 允许 file:// 协议（submodule 操作需要）。
func initGitRepo(t *testing.T, dir string) {
	t.Helper()
	for _, args := range [][]string{
		{"init", "-q", dir},
		{"-C", dir, "config", "user.email", "test@test"},
		{"-C", dir, "config", "user.name", "Test"},
		{"-C", dir, "config", "protocol.file.allow", "always"},
		{"-C", dir, "commit", "-q", "--allow-empty", "-m", "init"},
	} {
		cmd := exec.Command("git", args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
}

// runGitIn 等价于 `git -C dir <args...>`，报错时 t.Fatal 终止当前测试。
func runGitIn(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git -C %s %v: %v\n%s", dir, args, err, out)
	}
}

// TestResolveGitTopLevel 覆盖 resolveGitTopLevel 的 6 种场景：
//   - 非 git 路径 → ""
//   - git 仓库根 → 自己
//   - git 仓库深子目录 → 仓库根
//   - 路径不存在 → ""
//   - submodule 内部 → 该 submodule 自己（不爬出到外层主仓库）
//   - worktree → 该 worktree 自己
func TestResolveGitTopLevel(t *testing.T) {
	t.Run("non_git_path", func(t *testing.T) {
		if got := resolveGitTopLevel(t.TempDir()); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("git_root_itself", func(t *testing.T) {
		repo := t.TempDir()
		initGitRepo(t, repo)
		want, _ := filepath.EvalSymlinks(repo)
		if got := resolveGitTopLevel(repo); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("git_subdir", func(t *testing.T) {
		repo := t.TempDir()
		initGitRepo(t, repo)
		sub := filepath.Join(repo, "deep", "nested")
		act.Assert(os.MkdirAll(sub, 0755))
		want, _ := filepath.EvalSymlinks(repo)
		if got := resolveGitTopLevel(sub); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
	t.Run("missing_path", func(t *testing.T) {
		if got := resolveGitTopLevel(filepath.Join(t.TempDir(), "nope")); got != "" {
			t.Errorf("got %q, want empty", got)
		}
	})
	t.Run("submodule", func(t *testing.T) {
		mainRepo := t.TempDir()
		initGitRepo(t, mainRepo)
		subSrc := t.TempDir()
		initGitRepo(t, subSrc)
		// git submodule add 的 clone 子进程不继承 mainRepo 的 local config，
		// 需 -c 显式允许 file 协议（git ≥ 2.38 默认拒绝本地路径 submodule 源）。
		cmd := exec.Command("git", "-C", mainRepo, "-c", "protocol.file.allow=always", "submodule", "add", subSrc, "sub")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git submodule add: %v\n%s", err, out)
		}
		subInside := filepath.Join(mainRepo, "sub")
		want, _ := filepath.EvalSymlinks(subInside)
		if got := resolveGitTopLevel(subInside); got != want {
			t.Errorf("got %q, want %q (submodule 不应爬出到外层主仓库)", got, want)
		}
	})
	t.Run("worktree", func(t *testing.T) {
		// worktree 路径必须在 repo 外部。用一个共享 parent 目录放 repo + worktree。
		parent := t.TempDir()
		repo := filepath.Join(parent, "repo")
		act.Assert(os.MkdirAll(repo, 0755))
		initGitRepo(t, repo)
		runGitIn(t, repo, "branch", "wt-test")
		wtPath := filepath.Join(parent, "wt")
		runGitIn(t, repo, "worktree", "add", wtPath, "wt-test")
		want, _ := filepath.EvalSymlinks(wtPath)
		if got := resolveGitTopLevel(wtPath); got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	})
}

//   - session_paths 没有任何行（首次 picker）→ true
//   - session_paths 已有 3 行（chat/ask 创建时已插 / code/task/tutor picker 之后）→ false
//   - session_paths 已有 1 行（picker 完成后用户加 extras）→ false
//
// 不挑具体的 picker 路径是否符合预期（仅判定是否进入升级路径），
// 升级本身的正确性由 TestResolveGitTopLevel 6 场景覆盖。
func TestShouldUpgradeToGitRoot(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18912, tmp)

	// 1) session_paths 为空 → 首次 picker → 应升级
	if !shouldUpgradeToGitRoot("sid-empty") {
		t.Errorf("session_paths 为空：应升级")
	}

	// 2) session_paths 已有行 → 跳过
	prepSessionPaths(t, "sid-chat", 3)
	if shouldUpgradeToGitRoot("sid-chat") {
		t.Errorf("session_paths 已有 3 行（chat/ask）：应跳过升级")
	}

	// 3) session_paths 已有 1 行（添加 extras 之后）→ 跳过
	prepSessionPaths(t, "sid-extra", 1)
	if shouldUpgradeToGitRoot("sid-extra") {
		t.Errorf("session_paths 已有 1 行（picker 之后加 extras）：应跳过升级")
	}
}

// prepSessionPaths 在 cf.DB() 里建好用户 + session + 若干 session_paths 行（仅用于测试 setup）。
func prepSessionPaths(t *testing.T, sid string, pathRows int) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"u-"+sid, "", 0, "User "+sid)
	uid := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE login=?`, "u-"+sid).Uint("id")
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id) VALUES (?,?)`, sid, uid)
	for i := range pathRows {
		dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path) VALUES (?,?)`,
			sid, fmt.Sprintf("/tmp/prep-%s-%d", sid, i))
	}
}
