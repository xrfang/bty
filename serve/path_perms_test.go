package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
)

// TestLoadSessionPathsWritableSplit 验证 loadSessionPaths 按 writable 列把抽屉目录
// 分流到 RW/RO：项目目录恒可写，落在可写目录之下的只读条目被归一化剔除。
func TestLoadSessionPathsWritableSplit(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18917, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })

	const login = "path-perms-tester"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "PathPermsTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)

	const sid = "0190d5d0-1234-7000-8000-pp0000000001"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "path-perms")

	home := filepath.Join(tmp, "home")
	roDir := filepath.Join(tmp, "ro")
	rwDir := filepath.Join(tmp, "rw")
	roChild := filepath.Join(rwDir, "child")
	for _, p := range []string{home, roDir, rwDir, roChild} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, home)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sid, roDir)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,0)`, sid, rwDir)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sid, roChild)

	paths := loadSessionPaths(cf.DB(), uid, sid)
	if !slices.Contains(paths.RW, home) || !slices.Contains(paths.RW, rwDir) {
		t.Fatalf("RW 应含项目目录与 writable=1 的目录，实际: %v", paths.RW)
	}
	if !slices.Contains(paths.RO, roDir) {
		t.Fatalf("RO 应含 writable=0 的目录，实际: %v", paths.RO)
	}
	if slices.Contains(paths.RO, roChild) {
		t.Fatalf("祖先可写时子目录不应留在 RO（landlock 会反过来关写），实际: %v", paths.RO)
	}
	if slices.Contains(paths.RW, roDir) {
		t.Fatalf("writable=0 的目录不应进 RW，实际: %v", paths.RW)
	}
}

// TestApplySessionPathPermsHotUpdate 验证写权限开关在本回合内即时生效：
// 同一个 guard/cfg 实例被就地更新，不留到下一回合重建 toolbox。
func TestApplySessionPathPermsHotUpdate(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18918, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })

	const login = "path-perms-hot-tester"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "PathPermsHotTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)

	const sid = "0190d5d0-1234-7000-8000-pp0000000002"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "path-perms-hot")

	home := filepath.Join(tmp, "home")
	extra := filepath.Join(tmp, "extra")
	for _, p := range []string{home, extra} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	note := filepath.Join(extra, "note.md")
	if err := os.WriteFile(note, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, home)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sid, extra)

	if _, err := setupToolbox(loadSessionPaths(cf.DB(), uid, sid), taskAccumStub{}, login, sid); err != nil {
		t.Fatalf("setupToolbox: %v", err)
	}
	t.Cleanup(func() { clearSessionPerms(sid) })
	h, ok := sessionPermHandleOf(sid)
	if !ok {
		t.Fatal("setupToolbox 未登记运行态句柄")
	}

	if err := h.g.CheckWrite(note); err == nil {
		t.Fatal("初始 writable=0，写应被拒")
	}
	// 开写：DB 改完立刻热更新，同一 guard/cfg 实例上即可写
	dbop.Exec(cf.DB(), `UPDATE session_paths SET writable=1 WHERE session_id=? AND path=?`, sid, extra)
	applySessionPathPerms(sid)
	if err := h.g.CheckWrite(note); err != nil {
		t.Fatalf("开启写权限后应立即可写: %v", err)
	}
	if !h.cfg.RwxPaths.Contains(extra) || h.cfg.RoPaths.Contains(extra) {
		t.Fatalf("cfg 未同步开写：rwx=%v ro=%v", h.cfg.RwxPaths.List(), h.cfg.RoPaths.List())
	}
	// 关写：立即被拒，读仍放行
	dbop.Exec(cf.DB(), `UPDATE session_paths SET writable=0 WHERE session_id=? AND path=?`, sid, extra)
	applySessionPathPerms(sid)
	if err := h.g.CheckWrite(note); err == nil {
		t.Fatal("关闭写权限后应立即拒写")
	}
	if err := h.g.Check(note); err != nil {
		t.Fatalf("关闭写权限后仍应可读: %v", err)
	}
	if h.cfg.RwxPaths.Contains(extra) || !h.cfg.RoPaths.Contains(extra) {
		t.Fatalf("cfg 未同步关写：rwx=%v ro=%v", h.cfg.RwxPaths.List(), h.cfg.RoPaths.List())
	}
	// 无活跃回合的 sid 一律 no-op
	applySessionPathPerms("0190d5d0-1234-7000-8000-pp0000000003")
}

// execToolboxTool 执行 setupToolbox 产出的指定工具并返回 JSON 响应。
func execToolboxTool(t *testing.T, toolbox []*tool.Tool, name, args string) map[string]any {
	t.Helper()
	for _, tl := range toolbox {
		if tl.Name() != name {
			continue
		}
		parts, err := tl.Exec(context.Background(), args)
		if err != nil {
			return map[string]any{"ok": false, "error": err.Error()}
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(parts[0].Text), &m); err != nil {
			t.Fatalf("tool %s: invalid JSON %q: %v", name, parts[0].Text, err)
		}
		return m
	}
	t.Fatalf("tool not found: %s", name)
	return nil
}

// TestSetupToolboxAutoSwitchImplicitContent 验证自动换绑只看隐式 workdir 是否为空：
// 空目录 → 直接切到任务 workdir（目标无需事先在会话授权目录内）；
// 已有内容 → 拒绝，home 不变。
func TestSetupToolboxAutoSwitchImplicitContent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18919, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })

	const login = "auto-switch-tester"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "AutoSwitchTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)

	const sid = "0190d5d0-1234-7000-8000-pp0000000004"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "auto-switch")

	// 隐式 workdir 才会走自动换绑分支
	home := filepath.Join(userDataDir(login), sid, "workdir")
	projDir := filepath.Join(tmp, "proj")
	for _, p := range []string{home, projDir} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, home)

	paths := loadSessionPaths(cf.DB(), uid, sid)
	toolbox, err := setupToolbox(paths, taskAccumStub{}, login, sid)
	if err != nil {
		t.Fatalf("setupToolbox: %v", err)
	}
	t.Cleanup(func() { clearSessionPerms(sid) })

	taskID := execTaskNew(t, projDir)
	if m := execToolboxTool(t, toolbox, "task_plan",
		`{"task_id":"`+taskID+`","steps":[{"title":"s1","description":"d1"}]}`); m["ok"] != true {
		t.Fatalf("task_plan 失败: %v", m)
	}

	// 隐式 workdir 已有内容：拒绝换绑，home 不变
	if err := os.WriteFile(filepath.Join(home, "note.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := execToolboxTool(t, toolbox, "task_next_step", `{"task_id":"`+taskID+`"}`)
	if m["ok"] == true || !strings.Contains(fmt.Sprint(m["error"]), "已有内容") {
		t.Fatalf("隐式 workdir 有内容应拒绝自动换绑: %v", m)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE session_id=? AND is_home=1`, sid).Str("path"); got != home {
		t.Fatalf("home 不应被换绑: %q", got)
	}

	// 清空隐式 workdir 后：直接切到任务 workdir（该目录从未在本会话授权过）
	if err := os.Remove(filepath.Join(home, "note.md")); err != nil {
		t.Fatal(err)
	}
	m = execToolboxTool(t, toolbox, "task_next_step", `{"task_id":"`+taskID+`"}`)
	if m["ok"] != true {
		t.Fatalf("空隐式 workdir 应自动换绑: %v", m)
	}
	if got := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE session_id=? AND is_home=1`, sid).Str("path"); got != projDir {
		t.Fatalf("home 应切到任务 workdir %q，实际 %q", projDir, got)
	}
}
