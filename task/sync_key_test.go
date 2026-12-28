package task

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// initGitRepo 在 dir 初始化 git 仓库（commit 一个文件 + 配置 origin remote）。
// 返回仓库根。
func initGitRepo(t *testing.T, dir, remote string) string {
	t.Helper()
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, out)
		}
	}
	run("init", "-q")
	run("config", "user.email", "t@example.com")
	run("config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	run("add", "f")
	run("commit", "-q", "-m", "init")
	run("remote", "add", "origin", remote)
	return dir
}

// gitBranch 返回仓库当前分支名（git branch --show-current）。
func gitBranch(t *testing.T, dir string) string {
	t.Helper()
	out, err := exec.Command("git", "-C", dir, "branch", "--show-current").Output()
	if err != nil {
		t.Fatalf("git branch --show-current: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestBelongKeyFor 验证归属键映射的四个分支：
//  1. 会话派生 workdir（<base>/users/<login>/<sid>/workdir，sid 为 36 位 UUID）
//     → 用户级归属键 <base>/users/<login>，无需目录真实存在（正则命中即返回）
//  2. sid 非 36 位 UUID → 不匹配，委托 SyncKeyFor → canonicalPath
//  3. 缺 workdir 段 → 不匹配，委托 SyncKeyFor → canonicalPath
//  4. git 项目目录 → host/repo#branch（SyncKeyFor 原语义不变）
func TestBelongKeyFor(t *testing.T) {
	tmp := t.TempDir()
	login := "alice"
	sid := "0190d5d0-1234-7000-8000-000000000001" // UUID v7 格式

	// 1. 派生 workdir → 用户级键
	workdir := filepath.Join(tmp, "users", login, sid, "workdir")
	key, err := BelongKeyFor(workdir)
	if err != nil {
		t.Fatalf("派生 workdir 不应报错: %v", err)
	}
	want := filepath.Join(tmp, "users", login)
	if key != want {
		t.Fatalf("BelongKeyFor(%q)=%q, want %q", workdir, key, want)
	}

	// 2. 非 36 位 UUID 的 sid → 委托 SyncKeyFor（目录需真实存在）
	dir2 := filepath.Join(tmp, "users", login, "not-a-uuid", "workdir")
	if err := os.MkdirAll(dir2, 0755); err != nil {
		t.Fatal(err)
	}
	key2, err := BelongKeyFor(dir2)
	if err != nil {
		t.Fatalf("普通目录不应报错: %v", err)
	}
	if key2 != filepath.Clean(dir2) {
		t.Fatalf("BelongKeyFor(%q)=%q, want %q", dir2, key2, filepath.Clean(dir2))
	}

	// 3. 缺 workdir 段（<uuid> 后无 /workdir）→ 委托 SyncKeyFor
	dir3 := filepath.Join(tmp, "users", login, sid)
	if err := os.MkdirAll(dir3, 0755); err != nil {
		t.Fatal(err)
	}
	key3, err := BelongKeyFor(dir3)
	if err != nil {
		t.Fatalf("缺 workdir 段不应报错: %v", err)
	}
	if key3 != filepath.Clean(dir3) {
		t.Fatalf("BelongKeyFor(%q)=%q, want %q", dir3, key3, filepath.Clean(dir3))
	}

	// 4. git 项目目录 → host/repo#branch
	repo := initGitRepo(t, t.TempDir(), "git@example.com:user/repo.git")
	branch := gitBranch(t, repo)
	key4, err := BelongKeyFor(repo)
	if err != nil {
		t.Fatalf("git 项目不应报错: %v", err)
	}
	want4 := "example.com/user/repo#" + branch
	if key4 != want4 {
		t.Fatalf("BelongKeyFor(%q)=%q, want %q", repo, key4, want4)
	}

	// 5. 相对路径 → 报错（SyncKeyFor 语义透传）
	if _, err := BelongKeyFor("relative/path"); err == nil {
		t.Fatal("相对路径应报错")
	}
}
