package serve

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// runShell 在 dir 下跑 cmd，把 stdout/stderr 拼成字符串返回。
// 测试里需要初始化 git 仓库、add、commit，用 shell-out 比拉一堆 go-git API 简洁得多。
func runShell(t *testing.T, dir string, name string, args ...string) string {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %v failed in %s: %v\n%s", name, args, dir, err, out)
	}
	return strings.TrimSpace(string(out))
}

// initRepo 在 dir 下初始化一个 git 仓库，配置 user，写入 content/filename
// 并 commit。返回仓库根（=dir）。
func initRepo(t *testing.T, dir, filename, content string) string {
	t.Helper()
	runShell(t, dir, "git", "init", "-q")
	runShell(t, dir, "git", "config", "user.email", "test@example.com")
	runShell(t, dir, "git", "config", "user.name", "Test")
	if err := os.WriteFile(filepath.Join(dir, filename), []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	runShell(t, dir, "git", "add", filename)
	runShell(t, dir, "git", "commit", "-q", "-m", "init")
	return dir
}

// countAdded 统计 diff 输出里 "+" 开头、但不是 "+++" 文件头 的行数。
// 用来精确判断"哪个变化进入了这段 diff"。
func countAdded(out string) int {
	n := 0
	for line := range strings.SplitSeq(out, "\n") {
		if strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") {
			n++
		}
	}
	return n
}

// TestRunGitDiff_TwoStageSplit 验证 runGitDiff 的三组参数在 "已暂存一行 +
// 未暂存一行" 状态下的行为：
//
//	useStaged=true,  base=""     → git diff --cached        → 只显示 "staged-line" 是 +
//	useStaged=false, base=""     → git diff                 → 只显示 "unstaged-line" 是 +
//	useStaged=false, base="HEAD" → git diff HEAD            → 两行都是 +
//
// 这是这次修的 bug 的回归测试：之前 useStaged=false, base="" 因为 handler
// 默认补 base="HEAD"，实际跑的是 git diff HEAD，三段切分失效。
func TestRunGitDiff_TwoStageSplit(t *testing.T) {
	repo := initRepo(t, t.TempDir(), "foo.txt", "original\n")

	// index 暂存一行（"staged-line"），worktree 再额外编辑一行（"unstaged-line"）
	if err := os.WriteFile(filepath.Join(repo, "foo.txt"),
		[]byte("original\nstaged-line\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runShell(t, repo, "git", "add", "foo.txt")
	if err := os.WriteFile(filepath.Join(repo, "foo.txt"),
		[]byte("original\nstaged-line\nunstaged-line\n"), 0644); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name      string
		base      string
		useStaged bool
		wantAdded []string // 这些字符串必须以 "+" 开头出现在输出里（即作为"新增"被报告）
	}{
		{
			name:      "staged=true  → index vs HEAD，只有 staged-line 是 +",
			base:      "",
			useStaged: true,
			wantAdded: []string{"+staged-line"},
		},
		{
			name:      "staged=false base='' → worktree vs index，只有 unstaged-line 是 +（修复目标）",
			base:      "",
			useStaged: false,
			wantAdded: []string{"+unstaged-line"},
		},
		{
			name:      "staged=false base='HEAD' → worktree vs HEAD，两行都是 +",
			base:      "HEAD",
			useStaged: false,
			wantAdded: []string{"+staged-line", "+unstaged-line"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out, err := runGitDiff(repo, tc.base, "foo.txt", DiffModified, tc.useStaged)
			if err != nil {
				t.Fatalf("runGitDiff: %v", err)
			}
			for _, want := range tc.wantAdded {
				if !strings.Contains(out, want) {
					t.Errorf("expected output to contain %q, got:\n%s", want, out)
				}
			}
			// 关键：除了 wantAdded 之外，不该有别的"+"变化行。
			// countAdded == len(wantAdded) 即证明切分正确，不串台。
			if got := countAdded(out); got != len(tc.wantAdded) {
				t.Errorf("added-line count = %d, want %d\noutput:\n%s", got, len(tc.wantAdded), out)
			}
		})
	}
}

// TestRunGitDiff_EmptyBaseDoesNotImplyHead 是 handler 删 fallback 那一步的
// 专门断言：useStaged=false 时传空 base，必须走 `git diff`（无 ref），
// 绝不能被默认补成 "HEAD" 走 worktree vs HEAD。
//
// 准备一个文件"原始 → 暂存一行 → worktree 不动"的状态：
//   - worktree vs index → 应当为空（没未暂存变化）
//   - worktree vs HEAD  → 应当非空（有已暂存变化）
//
// 如果哪天又有人把 base="" 默认成 "HEAD"，这个测试会立刻爆。
func TestRunGitDiff_EmptyBaseDoesNotImplyHead(t *testing.T) {
	repo := initRepo(t, t.TempDir(), "foo.txt", "original\n")

	if err := os.WriteFile(filepath.Join(repo, "foo.txt"),
		[]byte("original\nnewly-staged\n"), 0644); err != nil {
		t.Fatal(err)
	}
	runShell(t, repo, "git", "add", "foo.txt")
	// worktree 不再额外编辑，所以 "worktree vs index" 应当为空

	outEmpty, err := runGitDiff(repo, "", "foo.txt", DiffModified, false)
	if err != nil {
		t.Fatalf("runGitDiff base='': %v", err)
	}
	if strings.TrimSpace(outEmpty) != "" {
		t.Errorf("base='' + useStaged=false 应为 worktree vs index（应为空），却返回：\n%s", outEmpty)
	}

	outHead, err := runGitDiff(repo, "HEAD", "foo.txt", DiffModified, false)
	if err != nil {
		t.Fatalf("runGitDiff base='HEAD': %v", err)
	}
	if !strings.Contains(outHead, "+newly-staged") {
		t.Errorf("base='HEAD' + useStaged=false 应为 worktree vs HEAD，应含 +newly-staged，实际：\n%s", outHead)
	}
}
