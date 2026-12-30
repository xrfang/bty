package task

import (
	"errors"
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

// emptyDir 模拟「隐式 workdir 为空」。
func emptyDir(string) bool { return false }

// TestSessionCtxGet task_get 对齐语义与 task_next_step 一致：一致放行、隐式空目录静默切换、显式报错。
func TestSessionCtxGet(t *testing.T) {
	s := newTestStore(t)
	id := newTaskWithWorkdir(t, s, "/home/alice/proj", StatusPlanning)
	// 一致：静默放行
	ts := Tools(s, nil, &SessionCtx{Workdir: "/home/alice/proj"})
	m := execTool(t, ts, "task_get", `{"task_id":"`+id+`"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("同目录应放行: %v", m)
	}
	// 隐式不一致（隐式 workdir 为空）：自动切换，返回 workdir_switched 告知（含新路径）
	var switched string
	sc := &SessionCtx{Workdir: "/home/bob/other", Implicit: true,
		DirHasContent: emptyDir,
		SwitchWorkdir: func(nw string) error { switched = nw; return nil }}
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

// TestSessionCtxNextStep task_next_step 三分支：一致放行、隐式空目录切换、显式拒绝。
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

	// 隐式不一致（隐式 workdir 为空）：自动切换并放行
	id2 := newTaskWithWorkdir(t, s, "/home/carol/new", StatusRunning)
	var switched string
	sc = &SessionCtx{Workdir: wd, Implicit: true,
		DirHasContent: emptyDir,
		SwitchWorkdir: func(nw string) error { switched = nw; return nil }}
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
		DirHasContent: emptyDir,
		SwitchWorkdir: func(string) error { return errors.New("磁盘满") }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id4+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "磁盘满") {
		t.Fatalf("切换失败应报错: %v", m)
	}
}

// TestAlignWorkdirImplicitDirContent 隐式 workdir 的自动换绑边界：
// 空目录放行并推进；已有内容则拒绝（不切换、不推进）；回调缺失 fail-closed。
func TestAlignWorkdirImplicitDirContent(t *testing.T) {
	s := newTestStore(t)
	wd := "/home/alice/proj"

	// 隐式 workdir 已有内容：拒绝，不切换、不推进
	id1 := newTaskWithWorkdir(t, s, "/home/carol/target", StatusRunning)
	sc := &SessionCtx{Workdir: wd, Implicit: true,
		DirHasContent: func(string) bool { return true },
		SwitchWorkdir: func(string) error { t.Fatal("有内容时不应发起切换"); return nil }}
	m := execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id1+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "已有内容") {
		t.Fatalf("隐式 workdir 有内容应拒绝: %v", m)
	}
	if sc.Workdir != wd {
		t.Fatalf("拒绝后会话 workdir 不应变化: %s", sc.Workdir)
	}
	var status int64 = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id1).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}

	// 回调缺失：无法判定空目录，fail-closed 拒绝
	id2 := newTaskWithWorkdir(t, s, "/home/dave/other", StatusRunning)
	sc = &SessionCtx{Workdir: wd, Implicit: true,
		SwitchWorkdir: func(string) error { t.Fatal("无法判定空目录时不应发起切换"); return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id2+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); ok || !strings.Contains(m["error"].(string), "是否为空") {
		t.Fatalf("回调缺失应拒绝: %v", m)
	}
	status = dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE task_id=?`, id2).Int("status")
	if status != StepRunning {
		t.Fatalf("拒绝后步骤不应推进: status=%d", status)
	}

	// 隐式 workdir 为空：放行并推进（目标目录无需事先授权）
	id3 := newTaskWithWorkdir(t, s, "/home/alice/proj/sub", StatusRunning)
	var switched string
	sc = &SessionCtx{Workdir: wd, Implicit: true,
		DirHasContent: emptyDir,
		SwitchWorkdir: func(nw string) error { switched = nw; return nil }}
	m = execTool(t, Tools(s, &fakeAccum{}, sc), "task_next_step",
		`{"task_id":"`+id3+`","prev_status":2,"prev_result":"完成"}`)
	if ok, _ := m["ok"].(bool); !ok {
		t.Fatalf("空隐式 workdir 应放行: %v", m)
	}
	if switched != "/home/alice/proj/sub" || sc.Workdir != "/home/alice/proj/sub" {
		t.Fatalf("切换未生效: switched=%q sc.Workdir=%q", switched, sc.Workdir)
	}
}
