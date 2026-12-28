package task

import (
	"fmt"
	"testing"
)

// TestSystemTaskAllowsPlan 验证 task_plan 不再限制系统任务：system=1 仅影响
// task_update 字段护栏，工具层 task_plan 对系统任务与普通任务行为一致。
func TestSystemTaskAllowsPlan(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	ts := Tools(s, &fakeAccum{}, newTestCtx(dir))

	sysID, err := s.CreateTask(dir, "数据库迁移：V1", "d", "", true, true)
	if err != nil {
		t.Fatalf("CreateTask(system=true): %v", err)
	}
	// 程序侧写入初始计划（Store.Plan 不受影响）
	if _, err := s.Plan(sysID, "", []map[string]string{{"title": "s1", "description": "d1"}}); err != nil {
		t.Fatalf("Plan: %v", err)
	}

	// 工具层 task_plan 对系统任务放行
	m := execTool(t, ts, "task_plan",
		fmt.Sprintf(`{"task_id":%q,"steps":[{"title":"改写","description":"d"}]}`, sysID))
	if m["ok"] != true {
		t.Fatalf("系统任务 task_plan 应被放行: %v", m)
	}
	steps := s.getSteps(sysID)
	if len(steps) != 1 || steps[0].Title != "改写" {
		t.Fatalf("系统任务计划应被改写: %+v", steps)
	}

	// 普通任务不受影响
	normalID, err := s.CreateTask(dir, "普通任务", "d", "", false, false)
	if err != nil {
		t.Fatalf("CreateTask(system=false): %v", err)
	}
	nm := execTool(t, ts, "task_plan",
		fmt.Sprintf(`{"task_id":%q,"steps":[{"title":"n1","description":"d"}]}`, normalID))
	if nm["ok"] != true {
		t.Fatalf("普通任务 task_plan 应成功: %v", nm)
	}
	if len(s.getSteps(normalID)) != 1 {
		t.Fatalf("普通任务应写入 1 个步骤: %+v", s.getSteps(normalID))
	}
}
