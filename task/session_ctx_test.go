package task

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// newTaskWithWorkdir 建带 workdir 的任务（running 状态，便于推进）。
func newTaskWithWorkdir(t *testing.T, s *Store, workdir, status string) string {
	t.Helper()
	id := newID("task-")
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, workdir, title, description, status, auto_advance)
		VALUES (?, 'test-key', ?, '测试任务', '测试描述', ?, 1)`, id, workdir, status)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, position, title, description, status)
		VALUES (?, ?, 1, '步骤一', '做事情', ?)`, newID("step-"), id, StepRunning)
	return id
}

// TestSessionCtxGet task_get 对齐语义与 task_next_step 一致：一致放行、隐式静默切换、显式报错。
func TestSessionCtxGet(t *testing.T) {
	s := newTestStore(t)
	id := newTaskWithWorkdir(t, s, "/home/alice/proj", StatusPlanning)
	// 一致：静默放行
	ts := Tools(s, nil, &SessionCtx{Workdir: "/home/alice/proj"})
	m := execTool(t, ts, "task_get", `{"task_id":"`+id+`"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("同目录应放行: %v", m)
	}
	// 隐式不一致：自动切换，返回 workdir_switched 告知（含新路径）
	var switched string
	sc := &SessionCtx{Workdir: "/home/bob/other", Implicit: true,
		AuthorizedDirs: []string{"/home/alice/proj"},
		SwitchWorkdir:  func(nw string) error { switched = nw; return nil }}
	m = execTool(t, Tools(s, nil, sc), "task_get", `{"task_id":"`+id+`"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("隐式应自动切换放行: %v", m)
	}
	if switched != "/home/alice/proj" || sc.Workdir != "/home/alice/proj" {
		t.Fatalf("切换未生效: switched=%q sc.Workdir=%q", switched, sc.Workdir)
	}
	msg, _ := m["workdir_switched"].(string)
	if !strings.Contains(msg, "/home/alice/proj") || !strings.Contains(msg, "/home/bob/other") {
		t.Fatalf("应返回 workdir_switched 且含新旧路径: %v", m)
	}
	// 同目录：不返回该字段
	m = execTool(t, Tools(s, nil, sc), "task_get", `{"task_id":"`+id+`"}`)
	if _, has := m["workdir_switched"]; has {
		t.Fatalf("同目录不应有 workdir_switched 字段: %v", m)
	}
	// 显式不一致：报错
	id2 := newTaskWithWorkdir(t, s, "/home/dave/x", StatusPlanning)
	sc = &SessionCtx{Workdir: "/home/bob/other", Implicit: false,
		SwitchWorkdir: func(string) error { t.Fatal("显式模式不应触发切换"); return nil }}
	m = execTool(t, Tools(s, nil, sc), "task_get", `{"task_id":"`+id2+`"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "不一致") {
		t.Fatalf("显式应报错: %v", m)
	}
	// nil sc：放行
	m = execTool(t, Tools(s, nil, nil), "task_get", `{"task_id":"`+id+`"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("nil sc 应放行: %v", m)
	}
}

// TestSessionCtxNextStep task_next_step 三分支：一致放行、隐式切换、显式拒绝。
func TestSessionCtxNextStep(t *testing.T) {
	s := newTestStore(t)
	wd := "/home/alice/proj"
	id := newTaskWithWorkdir(t, s, wd, StatusRunning)

	// 一致：放行并推进
	sc := &SessionCtx{Workdir: wd}
	ts := Tools(s, &fakeAccum{}, sc)
	m := execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("一致应放行: %v", m)
	}

	// 隐式不一致：自动切换并放行
	id2 := newTaskWithWorkdir(t, s, "/home/carol/new", StatusRunning)
	var switched string
	sc = &SessionCtx{Workdir: wd, Implicit: true,
		AuthorizedDirs: []string{"/home/carol/new"},
		SwitchWorkdir:  func(nw string) error { switched = nw; return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id2+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("隐式应自动切换放行: %v", m)
	}
	if switched != "/home/carol/new" || sc.Workdir != "/home/carol/new" {
		t.Fatalf("切换未生效: switched=%q sc.Workdir=%q", switched, sc.Workdir)
	}

	// 显式不一致：拒绝且不推进
	id3 := newTaskWithWorkdir(t, s, "/home/dave/x", StatusRunning)
	sc = &SessionCtx{Workdir: wd, Implicit: false,
		SwitchWorkdir: func(string) error { t.Fatal("显式模式不应触发切换"); return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id3+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "不一致") {
		t.Fatalf("显式应拒绝: %v", m)
	}
	// 步骤未被推进
	var status int64 = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id3).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}

	// 切换失败：报错不推进
	id4 := newTaskWithWorkdir(t, s, "/home/erin/y", StatusRunning)
	sc = &SessionCtx{Workdir: wd, Implicit: true,
		AuthorizedDirs: []string{"/home/erin/y"},
		SwitchWorkdir:  func(string) error { return errors.New("磁盘满") }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id4+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "磁盘满") {
		t.Fatalf("切换失败应报错: %v", m)
	}
}

// TestAlignWorkdirAuthorizedDirs 隐式换绑目标必须落在会话已授权目录集合内：
// 集合为空或未覆盖目标一律拒绝（不触发切换、不推进步骤），已授权目录的子目录放行。
func TestAlignWorkdirAuthorizedDirs(t *testing.T) {
	s := newTestStore(t)
	wd := "/home/alice/proj"

	// AuthorizedDirs 为空：fail-closed
	id1 := newTaskWithWorkdir(t, s, "/home/carol/target", StatusRunning)
	sc := &SessionCtx{Workdir: wd, Implicit: true,
		SwitchWorkdir: func(string) error { t.Fatal("未授权时不应发起切换"); return nil }}
	m := execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id1+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "不在本会话已授权目录内") {
		t.Fatalf("AuthorizedDirs 为空应拒绝: %v", m)
	}
	if sc.Workdir != wd {
		t.Fatalf("拒绝后会话 workdir 不应变化: %s", sc.Workdir)
	}
	var status int64 = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id1).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}

	// AuthorizedDirs 非空但不含目标：同样拒绝
	id2 := newTaskWithWorkdir(t, s, "/home/dave/other", StatusRunning)
	sc = &SessionCtx{Workdir: wd, Implicit: true, AuthorizedDirs: []string{"/home/alice/proj"},
		SwitchWorkdir: func(string) error { t.Fatal("未授权时不应发起切换"); return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id2+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "不在本会话已授权目录内") {
		t.Fatalf("不在授权集合内应拒绝: %v", m)
	}
	status = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id2).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}

	// 目标位于已授权目录子目录：放行并推进
	id3 := newTaskWithWorkdir(t, s, "/home/alice/proj/sub", StatusRunning)
	var switched string
	sc = &SessionCtx{Workdir: wd, Implicit: true, AuthorizedDirs: []string{"/home/alice/proj"},
		SwitchWorkdir: func(nw string) error { switched = nw; return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id3+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("已授权目录子目录应放行: %v", m)
	}
	if switched != "/home/alice/proj/sub" || sc.Workdir != "/home/alice/proj/sub" {
		t.Fatalf("切换未生效: switched=%q sc.Workdir=%q", switched, sc.Workdir)
	}
}

// TestAlignWorkdirSymlinkAndDotDotName 词法子目录名以 ".." 开头不应误拒；
// 注入 ResolvePath 后，指向授权范围外的 symlink 必须 fail-closed 拒绝。
func TestAlignWorkdirSymlinkAndDotDotName(t *testing.T) {
	s := newTestStore(t)
	root := t.TempDir()
	auth := filepath.Join(root, "auth")
	outside := filepath.Join(root, "outside")
	dotdot := filepath.Join(auth, "..data")
	for _, d := range []string{auth, outside, dotdot} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(auth, "escape")
	if err := os.Symlink(outside, link); err != nil {
		t.Fatal(err)
	}

	// "..data" 是合法子目录：词法判定不得被 ".." 前缀误杀
	id1 := newTaskWithWorkdir(t, s, dotdot, StatusRunning)
	var switched string
	sc := &SessionCtx{Workdir: auth, Implicit: true, AuthorizedDirs: []string{auth},
		ResolvePath:   filepath.EvalSymlinks,
		SwitchWorkdir: func(nw string) error { switched = nw; return nil }}
	m := execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id1+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); !ok || switched != dotdot {
		t.Fatalf("..data 子目录应放行: switched=%q m=%v", switched, m)
	}

	// symlink 词法在授权目录内、物理指向外部：拒绝且不切换、不推进
	id2 := newTaskWithWorkdir(t, s, link, StatusRunning)
	sc = &SessionCtx{Workdir: auth, Implicit: true, AuthorizedDirs: []string{auth},
		ResolvePath:   filepath.EvalSymlinks,
		SwitchWorkdir: func(string) error { t.Fatal("symlink 逃逸不应发起切换"); return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id2+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "不在本会话已授权目录内") {
		t.Fatalf("symlink 逃逸应拒绝: %v", m)
	}
	var status int64 = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id2).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}
}
