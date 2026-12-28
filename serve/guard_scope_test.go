package serve

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
)

// TestGuardROIsolation 验证守卫自持只读集合：两个独立实例（模拟同账号的
// 两个会话）间不共享 RO 授权，且 RO 只允许读。
func TestGuardROIsolation(t *testing.T) {
	dir := t.TempDir()
	extra := filepath.Join(dir, "extra")
	if err := os.MkdirAll(extra, 0o755); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(extra, "note.md")
	if err := os.WriteFile(file, []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	gA := tools.NewGuard()
	if err := gA.AddRO(extra); err != nil {
		t.Fatal(err)
	}
	// 模拟同账号另一会话的守卫：有自己可写的目录，但没加 extra
	gB := tools.NewGuard()
	if err := gB.AddRW(filepath.Join(dir, "other")); err != nil {
		t.Fatal(err)
	}
	if err := gB.Check(file); err == nil {
		t.Fatalf("gB 能读到 A 的 RO 路径 %s：只读集合发生了跨实例泄漏", file)
	}
	if err := gA.Check(file); err != nil {
		t.Fatalf("gA 应能读自己的 RO 路径 %s: %v", file, err)
	}
	if err := gA.CheckWrite(file); err == nil {
		t.Fatalf("gA 的 RO 路径 %s 不应可写", file)
	}
}

// findTool 从 toolbox 中按工具名查找工具，未找到返回 nil。
func findTool(box []*tool.Tool, name string) *tool.Tool {
	for _, t := range box {
		if t.Name() == name {
			return t
		}
	}
	return nil
}

// execFsRead 以工具调用方式读 path，返回错误（nil 表示守卫放行且读成功）。
func execFsRead(t *testing.T, box []*tool.Tool, path string) error {
	t.Helper()
	tr := findTool(box, "fs_read")
	if tr == nil {
		t.Fatal("toolbox 中缺少 fs_read 工具")
	}
	args, err := json.Marshal(map[string]string{"path": path})
	if err != nil {
		t.Fatal(err)
	}
	_, err = tr.Exec(context.Background(), string(args))
	return err
}

// TestSetupToolboxROScope 验证 setupToolbox 的授权口径：extras 的只读授权
// 属本会话（每轮 setupToolbox 新建的守卫持有），同账号另一会话的守卫读不到。
// 若只读集合回到按 login 的共享缓存，本用例会失败。
func TestSetupToolboxROScope(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18916, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })

	const login = "guard-scope-tester"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "GuardScopeTester")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)

	const sidA = "0190d5d0-1234-7000-8000-gs0000000001"
	const sidB = "0190d5d0-1234-7000-8000-gs0000000002"
	for _, sid := range []string{sidA, sidB} {
		dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "guard-scope")
	}

	homeA := filepath.Join(tmp, "homeA")
	homeB := filepath.Join(tmp, "homeB")
	extraA := filepath.Join(tmp, "extraA")
	extraB := filepath.Join(tmp, "extraB")
	for _, p := range []string{homeA, homeB, extraA, extraB} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	fileA := filepath.Join(extraA, "note.md")
	if err := os.WriteFile(fileA, []byte("secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sidA, homeA)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sidA, extraA)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sidB, homeB)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,0,0)`, sidB, extraB)

	boxA, err := setupToolbox(loadSessionPaths(cf.DB(), uid, sidA), taskAccumStub{}, login, sidA)
	if err != nil {
		t.Fatalf("setupToolbox(A): %v", err)
	}
	boxB, err := setupToolbox(loadSessionPaths(cf.DB(), uid, sidB), taskAccumStub{}, login, sidB)
	if err != nil {
		t.Fatalf("setupToolbox(B): %v", err)
	}

	// 用相对 home 的路径调用：绝对路径以 /tmp 开头会被虚拟路径映射（/tmp → 沙箱 tmp）改写。
	rel, err := filepath.Rel(homeA, fileA)
	if err != nil {
		t.Fatal(err)
	}
	if err := execFsRead(t, boxA, rel); err != nil {
		t.Fatalf("A 应能读自己的 extras 文件: %v", err)
	}
	if err := execFsRead(t, boxB, rel); err == nil {
		t.Fatalf("B 读到了 A 的 extras 文件 %s：只读授权按 login 泄漏到了其他会话", fileA)
	} else if !strings.Contains(err.Error(), "not allowed") {
		t.Fatalf("B 的拒绝原因应为路径不在授权范围，实际: %v", err)
	}
}
