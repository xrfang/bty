package serve

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// TestSwitchSessionHome 验证 switchSessionHome 的 DB 行为：旧 is_home 行被替换、extras 保留。
func TestSwitchSessionHome(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18914, tmp)
	register()
	const login = "ssw-tester"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SswTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	sid := "0190d5d0-1234-7000-8000-ssw0000000001"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "ssw-test")
	oldHome := filepath.Join(tmp, "old-proj")
	extra := filepath.Join(tmp, "extra-ro")
	for _, p := range []string{oldHome, extra} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, oldHome)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sid, extra)

	newHome := filepath.Join(tmp, "new-proj")
	if err := switchSessionHome(login, sid, newHome, tools.NewGuard()); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}
	// 旧 home 降级为只读条目（仍留在抽屉里），extras 保留
	rows := dbop.Query(cf.DB(), `SELECT path, is_home, writable FROM session_paths WHERE session_id=? ORDER BY path`, sid)
	defer rows.Close()
	var got []struct {
		path     string
		isHome   int64
		writable int64
	}
	for rows.Next() {
		var p string
		var h, w int
		if err := rows.Scan(&p, &h, &w); err != nil {
			t.Fatal(err)
		}
		got = append(got, struct {
			path     string
			isHome   int64
			writable int64
		}{p, int64(h), int64(w)})
	}
	if len(got) != 3 {
		t.Fatalf("应保留 3 行（新 home + 降级只读的旧 home + extra），实际 %d: %v", len(got), got)
	}
	// ORDER BY path：extra-ro → new-proj → old-proj
	if got[0].path != extra || got[0].isHome != 0 || got[0].writable != 0 {
		t.Fatalf("extra 行应保留: %+v", got[0])
	}
	if got[1].path != newHome || got[1].isHome != 1 || got[1].writable != 1 {
		t.Fatalf("新 home 行不符: %+v", got[1])
	}
	if got[2].path != oldHome || got[2].isHome != 0 || got[2].writable != 0 {
		t.Fatalf("旧 home 行应降级为只读: %+v", got[2])
	}
	if st, err := os.Stat(newHome); err != nil || !st.IsDir() {
		t.Fatalf("新 home 目录应已创建: %v", err)
	}
}

// TestSwitchSessionHomeSkillIndex 回归测试：切 home 时若新 workdir 的 skill 索引需要变更，
// switchSessionHome 不得在事务内调用 rebuildSkillIndex（否则写-写自等待 SQLITE_BUSY panic）。
func TestSwitchSessionHomeSkillIndex(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18915, tmp)
	register()
	const login = "ssw-tester2"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SswTester2")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	sid := "0190d5d0-1234-7000-8000-ssw0000000002"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "ssw-skill-test")

	newHome := filepath.Join(tmp, "new-proj-skill")
	skillDir := filepath.Join(newHome, ".botany", "skills", "regression-helper")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillMD := "---\nname: regression-helper\ndescription: 回归测试用 skill\n---\n\nbody\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := switchSessionHome(login, sid, newHome, tools.NewGuard()); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}

	// session_paths 已写入 is_home=1 行
	if n := dbop.QueryRow(cf.DB(),
		`SELECT COUNT(*) AS c FROM session_paths WHERE session_id=? AND path=? AND is_home=1`,
		sid, newHome).Uint("c"); n != 1 {
		t.Fatalf("session_paths 应有新 home 行（is_home=1），实际 %d", n)
	}

	// skill 表中出现新 workdir scope 的条目
	desc := dbop.QueryRow(cf.DB(),
		`SELECT description FROM skill WHERE scope=? AND name='regression-helper'`,
		newHome).Str("description")
	if desc == "" {
		t.Fatalf("skill 表应含 scope=%s 的 regression-helper 条目", newHome)
	}
	if desc != "回归测试用 skill" {
		t.Fatalf("skill description 不符: %q", desc)
	}
}

// pathRowState 查询 session_paths 某条目的 (存在, is_home, writable)。
func pathRowState(sid, path string) (bool, int64, int64) {
	rec := dbop.QueryRow(cf.DB(),
		`SELECT is_home, writable FROM session_paths WHERE session_id=? AND path=?`, sid, path)
	if rec == nil {
		return false, 0, 0
	}
	return true, rec.Int("is_home"), rec.Int("writable")
}

// TestSwitchSessionHomeImplicitWithContent：隐式 workdir 有内容时换绑，旧行降级为只读保留。
func TestSwitchSessionHomeImplicitWithContent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18916, tmp)
	register()
	const login = "ssw-tester3"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SswTester3")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	sid := "0190d5d0-1234-7000-8000-ssw0000000003"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "ssw-implicit-content")

	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	if err := os.MkdirAll(implicitHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(implicitHome, "notes.md"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, implicitHome)

	newHome := filepath.Join(tmp, "new-proj-implicit1")
	if err := switchSessionHome(login, sid, newHome, tools.NewGuard()); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}
	if ok, isHome, writable := pathRowState(sid, newHome); !ok || isHome != 1 || writable != 1 {
		t.Fatalf("新 home 行应为 is_home=1,writable=1，实际 exists=%v is_home=%d writable=%d", ok, isHome, writable)
	}
	if ok, isHome, writable := pathRowState(sid, implicitHome); !ok || isHome != 0 || writable != 0 {
		t.Fatalf("有内容的旧隐式 workdir 应保留为只读（is_home=0,writable=0），实际 exists=%v is_home=%d writable=%d", ok, isHome, writable)
	}
}

// TestSwitchSessionHomeImplicitEmpty：隐式 workdir 为空时换绑，旧行直接删除。
func TestSwitchSessionHomeImplicitEmpty(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18917, tmp)
	register()
	const login = "ssw-tester4"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SswTester4")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	sid := "0190d5d0-1234-7000-8000-ssw0000000004"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "ssw-implicit-empty")

	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	if err := os.MkdirAll(implicitHome, 0o755); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, implicitHome)

	newHome := filepath.Join(tmp, "new-proj-implicit2")
	if err := switchSessionHome(login, sid, newHome, tools.NewGuard()); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}
	if ok, isHome, writable := pathRowState(sid, newHome); !ok || isHome != 1 || writable != 1 {
		t.Fatalf("新 home 行应为 is_home=1,writable=1，实际 exists=%v is_home=%d writable=%d", ok, isHome, writable)
	}
	if ok, _, _ := pathRowState(sid, implicitHome); ok {
		t.Fatalf("空的旧隐式 workdir 行应被删除")
	}
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS c FROM session_paths WHERE session_id=?`, sid).Uint("c"); n != 1 {
		t.Fatalf("应只剩新 home 一行，实际 %d", n)
	}
}

// TestSwitchSessionHomeImplicitRuntimePerms：替隐式 workdir 换绑后，当前活跃回合的运行态
// （guard 与沙箱 cfg）必须同步：旧目录从可写集合摸除、转为只读，沙箱 WorkDir 指向新 home。
func TestSwitchSessionHomeImplicitRuntimePerms(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18920, tmp)
	register()
	const login = "ssw-tester5"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SswTester5")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	sid := "0190d5d0-1234-7000-8000-ssw0000000005"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "ssw-runtime")

	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	if err := os.MkdirAll(implicitHome, 0o755); err != nil {
		t.Fatal(err)
	}
	note := filepath.Join(implicitHome, "notes.md")
	if err := os.WriteFile(note, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, implicitHome)

	// 模拟活跃回合：旧隐式 workdir 当前可写
	paths := loadSessionPaths(cf.DB(), uid, sid)
	g := tools.NewGuard()
	if err := g.AddRW(paths.RW...); err != nil {
		t.Fatalf("AddRW: %v", err)
	}
	if err := g.AddRO(paths.RO...); err != nil {
		t.Fatalf("AddRO: %v", err)
	}
	if err := g.CheckWrite(note); err != nil {
		t.Fatalf("换绑前旧 workdir 应可写: %v", err)
	}
	cfg := newSandboxConfig(paths, sandboxRoPaths(cf.DB())...)
	registerSessionPerms(sid, &sessionPermHandle{g: g, cfg: cfg, grw: paths.RW, gro: paths.RO})
	t.Cleanup(func() { clearSessionPerms(sid) })

	newHome := filepath.Join(tmp, "new-proj-runtime")
	if err := switchSessionHome(login, sid, newHome, g); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}

	// 运行态 guard：旧 workdir 不可写但可读
	if err := g.CheckWrite(note); err == nil {
		t.Fatal("换绑后旧隐式 workdir 应拒写")
	}
	if err := g.Check(note); err != nil {
		t.Fatalf("换绑后旧隐式 workdir 应仍可读: %v", err)
	}
	// 运行态沙箱 cfg：rwx/ro 与 WorkDir 同步
	if cfg.RwxPaths.Contains(implicitHome) || !cfg.RoPaths.Contains(implicitHome) {
		t.Fatalf("cfg 未同步降级旧 workdir：rwx=%v ro=%v", cfg.RwxPaths.List(), cfg.RoPaths.List())
	}
	if cfg.WorkDir != newHome {
		t.Fatalf("cfg.WorkDir 应指向新 home %q，实际 %q", newHome, cfg.WorkDir)
	}
}

// TestDirHasContent 验证 dirHasContent 的保守判定：只有确定不存在才返回 false。
func TestDirHasContent(t *testing.T) {
	tmp := t.TempDir()
	if dirHasContent(filepath.Join(tmp, "nope")) {
		t.Fatal("不存在的目录应返回 false")
	}
	empty := filepath.Join(tmp, "empty")
	file := filepath.Join(tmp, "file.txt")
	if err := os.MkdirAll(empty, 0o755); err != nil {
		t.Fatal(err)
	}
	if dirHasContent(empty) {
		t.Fatal("空目录应返回 false")
	}
	if err := os.WriteFile(file, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !dirHasContent(file) {
		t.Fatal("非目录（文件）应保守按有内容返回 true")
	}
	if err := os.WriteFile(filepath.Join(empty, "a.md"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !dirHasContent(empty) {
		t.Fatal("有内容的目录应返回 true")
	}
}

// TestHandleAddPathImplicitWithContent：handleAddPath 换绑时隐式 workdir 有内容 → 降级只读保留。
func TestHandleAddPathImplicitWithContent(t *testing.T) {
	uid, login := setupHistoryTest(t, 18918)
	const sid = "0190d5d0-1234-7000-8000-000impladd01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "paths-implicit-content")

	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	if err := os.MkdirAll(implicitHome, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(implicitHome, "draft.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, implicitHome)

	newHome := filepath.Join(t.TempDir(), "proj-b")
	if err := os.MkdirAll(newHome, 0o755); err != nil {
		t.Fatal(err)
	}
	a := arg.Acquire()
	defer a.Release()
	a.WithContext("uid", uid)
	a.Set("sid", sid)
	a.Set("path", newHome)
	a.Set("home", true)
	res := handleAddPath(a, nil, httptest.NewRequest("POST", "/api/paths/"+sid, nil))
	rep, ok := res.(hap.ReplySpec)
	if !ok || rep.Code != http.StatusOK {
		t.Fatalf("handleAddPath 返回=%v", res)
	}
	if ok, isHome, writable := pathRowState(sid, implicitHome); !ok || isHome != 0 || writable != 0 {
		t.Fatalf("有内容的旧隐式 workdir 应保留为只读，实际 exists=%v is_home=%d writable=%d", ok, isHome, writable)
	}
	if ok, isHome, _ := pathRowState(sid, newHome); !ok || isHome != 1 {
		t.Fatalf("新 home 行应为 is_home=1，实际 exists=%v is_home=%d", ok, isHome)
	}
}

// TestHandleAddPathImplicitEmpty：handleAddPath 换绑时隐式 workdir 为空 → 旧行删除。
func TestHandleAddPathImplicitEmpty(t *testing.T) {
	uid, login := setupHistoryTest(t, 18919)
	const sid = "0190d5d0-1234-7000-8000-000impladd02"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "paths-implicit-empty")

	implicitHome := filepath.Join(userDataDir(login), sid, "workdir")
	if err := os.MkdirAll(implicitHome, 0o755); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, implicitHome)

	newHome := filepath.Join(t.TempDir(), "proj-c")
	if err := os.MkdirAll(newHome, 0o755); err != nil {
		t.Fatal(err)
	}
	a := arg.Acquire()
	defer a.Release()
	a.WithContext("uid", uid)
	a.Set("sid", sid)
	a.Set("path", newHome)
	a.Set("home", true)
	res := handleAddPath(a, nil, httptest.NewRequest("POST", "/api/paths/"+sid, nil))
	rep, ok := res.(hap.ReplySpec)
	if !ok || rep.Code != http.StatusOK {
		t.Fatalf("handleAddPath 返回=%v", res)
	}
	if ok, _, _ := pathRowState(sid, implicitHome); ok {
		t.Fatalf("空的旧隐式 workdir 行应被删除")
	}
	if ok, isHome, _ := pathRowState(sid, newHome); !ok || isHome != 1 {
		t.Fatalf("新 home 行应为 is_home=1，实际 exists=%v is_home=%d", ok, isHome)
	}
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS c FROM session_paths WHERE session_id=?`, sid).Uint("c"); n != 1 {
		t.Fatalf("应只剩新 home 一行，实际 %d", n)
	}
}
