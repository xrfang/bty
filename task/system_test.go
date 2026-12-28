package task

import (
	"fmt"
	"testing"
)

// TestSystemFlag 验证系统任务标记：CreateTask 打标、getTask 读回、
// task_new 恒不打标、task_get 返回体不暴露 system 字段。
func TestSystemFlag(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()

	// 程序化入口打标
	sysID, err := s.CreateTask(dir, "数据库迁移：V1", "d", "", true, true)
	if err != nil {
		t.Fatalf("CreateTask(system=true): %v", err)
	}
	got, err := s.getTask(sysID)
	if err != nil {
		t.Fatalf("getTask: %v", err)
	}
	if !got.System {
		t.Fatal("系统任务应读回 System=true")
	}

	// 普通程序化任务不打标
	normalID, err := s.CreateTask(dir, "普通", "d", "", false, false)
	if err != nil {
		t.Fatalf("CreateTask(system=false): %v", err)
	}
	if n, err := s.getTask(normalID); err != nil || n.System {
		t.Fatalf("普通任务 System 应为 false: %+v %v", n, err)
	}

	// task_new 恒不打标
	ts := Tools(s, &fakeAccum{}, newTestCtx(dir))
	m := execTool(t, ts, "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"标题","description":"描述"}`, dir))
	if m["ok"] != true {
		t.Fatalf("task_new 失败: %v", m)
	}
	newID, _ := m["task_id"].(string)
	if n, err := s.getTask(newID); err != nil || n.System {
		t.Fatalf("task_new 建出的任务 System 应为 false: %+v %v", n, err)
	}

	// task_get 返回体不得包含 system 字段（系统任务与普通任务都要查）
	for _, id := range []string{sysID, normalID, newID} {
		gm := execTool(t, ts, "task_get", `{"task_id":"`+id+`"}`)
		if gm["ok"] != true {
			t.Fatalf("task_get 失败: %v", gm)
		}
		if _, has := gm["system"]; has {
			t.Fatalf("task_get 返回体不应暴露 system 字段: %v", gm)
		}
	}
}
