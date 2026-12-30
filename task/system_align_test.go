package task

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

// TestSystemTaskSkipsAlign 验证系统任务跳过会话目录对齐：显式绑定会话（Implicit=false）
// 且 workdir 与任务不一致时，task_get / task_next_step 均放行且会话 home 不被切换；
// 普通任务行为不变（显式拒绝 / 隐式切换）。
func TestSystemTaskSkipsAlign(t *testing.T) {
	s := newTestStore(t)
	sessWD := t.TempDir()
	taskWD := t.TempDir()

	sysID, err := s.CreateTask(taskWD, "数据库迁移：V1", "d", "", true, true)
	if err != nil {
		t.Fatalf("CreateTask(system=true): %v", err)
	}
	normalID, err := s.CreateTask(taskWD, "普通任务", "d", "", true, false)
	if err != nil {
		t.Fatalf("CreateTask(system=false): %v", err)
	}

	authCalls := 0
	sc := &SessionCtx{
		Workdir:          sessWD,
		Implicit:         false, // 显式绑定：普通任务必须被拒绝
		WorkdirValidator: func(string) error { return nil },
		EnsureSystemTaskAuth: func() error {
			authCalls++
			return nil
		},
	}
	ts := Tools(s, nil, sc)

	// 系统任务：task_get 放行、不切换会话 home、不返回 workdir_switched
	gm := execTool(t, ts, "task_get", `{"task_id":"`+sysID+`"}`)
	if gm["ok"] != true {
		t.Fatalf("系统任务 task_get 应放行: %v", gm)
	}
	if _, has := gm["workdir_switched"]; has {
		t.Fatalf("系统任务不应触发目录切换: %v", gm)
	}
	if sc.Workdir != sessWD {
		t.Fatalf("会话 home 不得被切换: %s", sc.Workdir)
	}
	if authCalls != 1 {
		t.Fatalf("进入系统任务应调用一次授权回调，实际 %d 次", authCalls)
	}

	// 系统任务：task_next_step 放行并推进
	if _, err := s.taskPlan(sysID, "", []map[string]string{{"title": "s1", "description": "d1"}}); err != nil {
		t.Fatalf("taskPlan: %v", err)
	}
	nm := execTool(t, ts, "task_next_step", `{"task_id":"`+sysID+`"}`)
	if nm["ok"] != true {
		t.Fatalf("系统任务 task_next_step 应放行: %v", nm)
	}
	if sc.Workdir != sessWD {
		t.Fatalf("会话 home 不得被切换: %s", sc.Workdir)
	}
	if authCalls != 2 {
		t.Fatalf("task_next_step 应再次授权，实际累计 %d 次", authCalls)
	}

	// 普通任务：显式绑定下仍被拒绝，且不触发系统授权
	before := authCalls
	gm = execTool(t, ts, "task_get", `{"task_id":"`+normalID+`"}`)
	if gm["ok"] == true {
		t.Fatalf("普通任务在显式绑定会话下应被拒绝: %v", gm)
	}
	if !strings.Contains(fmt.Sprint(gm["error"]), "已绑定项目目录") {
		t.Fatalf("拒绝原因不符: %v", gm)
	}
	if authCalls != before {
		t.Fatalf("普通任务不应触发系统授权回调")
	}

	// 普通任务：隐式会话仍按原语义自动切换
	switched := ""
	sc2 := &SessionCtx{
		Workdir:              sessWD,
		Implicit:             true,
		DirHasContent:        func(string) bool { return false },
		WorkdirValidator:     func(string) error { return nil },
		EnsureSystemTaskAuth: func() error { return nil },
		SwitchWorkdir: func(nw string) error {
			switched = nw
			return nil
		},
	}
	gm = execTool(t, Tools(s, nil, sc2), "task_get", `{"task_id":"`+normalID+`"}`)
	if gm["ok"] != true || switched != taskWD || sc2.Workdir != taskWD {
		t.Fatalf("隐式会话应自动切换到任务 workdir: %v switched=%s home=%s", gm, switched, sc2.Workdir)
	}
}

// TestSystemTaskAuthFailureBlocks 授权回调报错时 task_get / task_next_step 均被阻断，
// 步骤状态不得推进。
func TestSystemTaskAuthFailureBlocks(t *testing.T) {
	s := newTestStore(t)
	sysID, err := s.CreateTask(t.TempDir(), "数据库迁移：V1", "d", "", true, true)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if _, err := s.taskPlan(sysID, "", []map[string]string{{"title": "s1", "description": "d1"}}); err != nil {
		t.Fatalf("taskPlan: %v", err)
	}
	sc := &SessionCtx{
		Workdir:          t.TempDir(),
		WorkdirValidator: func(string) error { return nil },
		EnsureSystemTaskAuth: func() error {
			return errors.New("注册数据库写路径失败")
		},
	}
	ts := Tools(s, nil, sc)

	if gm := execTool(t, ts, "task_get", `{"task_id":"`+sysID+`"}`); gm["ok"] == true ||
		!strings.Contains(fmt.Sprint(gm["error"]), "注册数据库写路径失败") {
		t.Fatalf("授权失败时 task_get 应报错: %v", gm)
	}
	if nm := execTool(t, ts, "task_next_step", `{"task_id":"`+sysID+`"}`); nm["ok"] == true {
		t.Fatalf("授权失败时 task_next_step 应被阻断: %v", nm)
	}
	if tk, err := s.getTask(sysID); err != nil || tk.Status != StatusPlanning {
		t.Fatalf("授权失败不得推进任务状态: %+v %v", tk, err)
	}
	if steps := s.getSteps(sysID); len(steps) != 1 || steps[0].Status != StepPending {
		t.Fatalf("授权失败不得推进步骤状态: %+v", steps)
	}

	// 未注入授权回调同样拒绝（fail-closed）
	scNil := &SessionCtx{Workdir: t.TempDir(), WorkdirValidator: func(string) error { return nil }}
	if gm := execTool(t, Tools(s, nil, scNil), "task_get", `{"task_id":"`+sysID+`"}`); gm["ok"] == true ||
		!strings.Contains(fmt.Sprint(gm["error"]), "未注入授权回调") {
		t.Fatalf("未注入授权回调时应拒绝: %v", gm)
	}
}
