package serve

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
)

// makeTree 在 dir 下创建一组目录，用于测试 snapshot 行为。
// spec 是相对路径的有序列表，每行一个；空目录即可。
func makeTree(t *testing.T, dir string, spec []string) {
	t.Helper()
	for _, p := range spec {
		act := filepath.Join(dir, p)
		if err := os.MkdirAll(act, 0755); err != nil {
			t.Fatalf("MkdirAll(%q): %v", act, err)
		}
	}
}

// countSubdirs 递归统计 dirInfo 树中的节点总数（含根）。
func countSubdirs(info dirInfo) int {
	n := 0
	stack := []dirInfo{info}
	for len(stack) > 0 {
		top := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		n++
		stack = append(stack, top.Subdirs...)
	}
	return n
}

// zeroPad 把 n 左填充 0 到 width 位。
func zeroPad(n, width int) string {
	s := ""
	for n > 0 {
		s = string(rune('0'+n%10)) + s
		n /= 10
	}
	for len(s) < width {
		s = "0" + s
	}
	return s
}

// ---------- readOneDir ----------

func TestReadOneDir_FilterAndSort(t *testing.T) {
	dir := t.TempDir()
	must := func(p string) {
		if err := os.MkdirAll(filepath.Join(dir, p), 0755); err != nil {
			t.Fatal(err)
		}
	}
	// 应保留（按字典序）
	must("zeta")
	must("alpha")
	must("mid")
	// 应被过滤
	must(".hidden")
	must(".git")
	must(".DS_Store")
	must("Thumbs.db")
	// 普通文件应被过滤
	if err := os.WriteFile(filepath.Join(dir, "file.txt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	got := readOneDir(dir, "")
	if got.Path != "" {
		t.Errorf("Path = %q, want \"\"", got.Path)
	}
	want := []string{"alpha", "mid", "zeta"}
	if len(got.Subdirs) != len(want) {
		t.Fatalf("Subdirs count = %d, want %d (%v)", len(got.Subdirs), len(want), got.Subdirs)
	}
	for i, sd := range got.Subdirs {
		if sd.Path != want[i] {
			t.Errorf("Subdirs[%d].Path = %q, want %q", i, sd.Path, want[i])
		}
		if len(sd.Subdirs) != 0 {
			t.Errorf("Subdirs[%d] 应为 stub (空 Subdirs)，got %d 个", i, len(sd.Subdirs))
		}
	}
}

func TestReadOneDir_Nonexistent(t *testing.T) {
	got := readOneDir(t.TempDir(), "no/such/dir")
	if got.Path != "no/such/dir" {
		t.Errorf("Path = %q, want \"no/such/dir\"", got.Path)
	}
	if len(got.Subdirs) != 0 {
		t.Errorf("Subdirs 应为空，got %d", len(got.Subdirs))
	}
}

// ---------- scanSnapshot ----------

func TestScanSnapshot_NoTruncation(t *testing.T) {
	dir := t.TempDir()
	spec := []string{
		"a", "a/a1", "a/a2",
		"b", "b/b1",
		"c",
	}
	makeTree(t, dir, spec)

	info, truncated := scanSnapshot(dir)
	if truncated {
		t.Errorf("小树不应截断")
	}
	if got := countSubdirs(info); got != len(spec)+1 {
		t.Errorf("节点数 = %d, want %d", got, len(spec)+1)
	}
	if len(info.Subdirs) != 3 || info.Subdirs[0].Path != "a" || info.Subdirs[2].Path != "c" {
		t.Errorf("根 Subdirs = %v, want [a b c]", info.Subdirs)
	}
}

func TestScanSnapshot_Truncation(t *testing.T) {
	dir := t.TempDir()
	// 1500 个一级子目录：count=1（根）+ 1500 = 1501 > 1000 → 截断
	spec := make([]string, 1500)
	for i := range spec {
		spec[i] = filepath.Join("d", "n"+zeroPad(i, 4))
	}
	makeTree(t, dir, spec)

	info, truncated := scanSnapshot(dir)
	if !truncated {
		t.Errorf("1500 个子目录必然截断，truncated=false")
	}
	if got := countSubdirs(info); got > 1000 {
		t.Errorf("截断时节点数 = %d, want ≤ 1000", got)
	}
	if got := countSubdirs(info); got < 2 {
		t.Errorf("截断时仍应至少包含根 + 一些子目录，got %d", got)
	}
}

func TestScanSnapshot_Boundary(t *testing.T) {
	// 恰好 1000 节点：1（根）+ 999 children = 1000，恰好不截断
	dir := t.TempDir()
	spec := make([]string, 999)
	for i := range spec {
		spec[i] = "c" + zeroPad(i, 4)
	}
	makeTree(t, dir, spec)

	info, truncated := scanSnapshot(dir)
	if truncated {
		t.Errorf("恰好 1000 个节点不应截断，got truncated=true")
	}
	if got := countSubdirs(info); got != 1000 {
		t.Errorf("节点数 = %d, want 1000", got)
	}

	// 加 1 个 → 1001 节点，截断
	if err := os.MkdirAll(filepath.Join(dir, "c1000"), 0755); err != nil {
		t.Fatal(err)
	}
	info, truncated = scanSnapshot(dir)
	if !truncated {
		t.Errorf("1001 个节点应截断，got truncated=false")
	}
	if got := countSubdirs(info); got != 1000 {
		t.Errorf("截断时节点数 = %d, want 1000", got)
	}
}

func TestScanSnapshot_WideDirectory(t *testing.T) {
	// 1 根 + 500 子目录 + 每个子目录有 2 个孙目录 = 1501 节点
	dir := t.TempDir()
	spec := make([]string, 0, 1500)
	for i := range 500 {
		name := "d" + zeroPad(i, 4)
		spec = append(spec, name, filepath.Join(name, "x"), filepath.Join(name, "y"))
	}
	makeTree(t, dir, spec)

	info, truncated := scanSnapshot(dir)
	if !truncated {
		t.Errorf("1501 节点必然截断")
	}
	if got := countSubdirs(info); got > 1000 {
		t.Errorf("节点数 = %d, want ≤ 1000", got)
	}
}

func TestLandlockInfo_ProcessUser(t *testing.T) {
	u, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	got := (chatCtx{}).landlockInfo(sessionPaths{Home: "/project", Sandbox: "/root"})
	for _, want := range []string{
		"BTY_PROCESS_USER = " + u.Username,
		"ssh " + u.Username + "@localhost",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("上下文应包含 %q，实际:\n%s", want, got)
		}
	}
}

// ---------- projectTree ----------

func TestProjectTree_EmptyHome(t *testing.T) {
	cc := chatCtx{}
	if got := cc.projectTree(""); got != "" {
		t.Errorf("home=\"\" 应返回 \"\", got %q", got)
	}
}

func TestProjectTree_NonexistentHome(t *testing.T) {
	cc := chatCtx{}
	got := cc.projectTree("/no/such/path")
	if got == "" {
		t.Fatal("不应返回空")
	}
	if !strings.Contains(got, "PROJECT_HOME = /no/such/path") {
		t.Errorf("应包含 PROJECT_HOME 行，got:\n%s", got)
	}
	if strings.Contains(got, "目录数量超过1000") {
		t.Errorf("不应包含截断注释")
	}
}

func TestProjectTree_Normal(t *testing.T) {
	dir := t.TempDir()
	makeTree(t, dir, []string{"src", "docs", "docs/guide"})

	cc := chatCtx{}
	got := cc.projectTree(dir)
	if got == "" {
		t.Fatal("不应返回空")
	}
	wantParts := []string{
		"\n当前项目的目录结构如下：",
		"PROJECT_HOME = " + dir,
		"- src/",
		"- docs/",
		"- guide/",
	}
	for _, p := range wantParts {
		if !strings.Contains(got, p) {
			t.Errorf("输出应包含 %q，实际:\n%s", p, got)
		}
	}
	if strings.Contains(got, "目录数量超过1000") {
		t.Errorf("小树不应包含截断注释")
	}
}

func TestProjectTree_Truncated(t *testing.T) {
	dir := t.TempDir()
	spec := make([]string, 1500)
	for i := range spec {
		spec[i] = filepath.Join("d", "n"+zeroPad(i, 4))
	}
	makeTree(t, dir, spec)

	cc := chatCtx{}
	got := cc.projectTree(dir)
	if got == "" {
		t.Fatal("不应返回空")
	}
	wantParts := []string{
		"\n当前项目的目录结构如下（目录数量超过1000，部分深层目录未列出）：",
		"PROJECT_HOME = " + dir,
	}
	for _, p := range wantParts {
		if !strings.Contains(got, p) {
			t.Errorf("输出应包含 %q，实际:\n%s", p, got)
		}
	}
}
