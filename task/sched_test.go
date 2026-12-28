package task

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// TestCreateScheduledTask 验证定时任务占位 task 的立项语义：
// 不绑定项目（sync_key/workdir 为空）、sched_id 记录来源定义、
// 初始 planning 且 auto_advance=1（执行会话无人值守，步骤间不能停下等确认）。
func TestCreateScheduledTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id, err := store.CreateScheduledTask("sched-abc", "服务巡检", "等待调度，计划执行时间 2025-01-02 09:00", "无人值守，禁止提问")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}
	if !strings.HasPrefix(id, "task-") {
		t.Fatalf("task id 前缀错误: %q", id)
	}
	got, err := store.getTask(id)
	if err != nil {
		t.Fatalf("getTask: %v", err)
	}
	if got.SyncKey != "" || got.Workdir != "" {
		t.Fatalf("定时任务不应绑定项目: sync_key=%q workdir=%q", got.SyncKey, got.Workdir)
	}
	if got.SchedID != "sched-abc" {
		t.Fatalf("sched_id 应为 sched-abc, got %q", got.SchedID)
	}
	if got.Status != StatusPlanning {
		t.Fatalf("初始状态应为 planning, got %q", got.Status)
	}
	if !got.AutoAdvance {
		t.Fatal("定时任务应 auto_advance=1")
	}
	if got.ResultClass != "" {
		t.Fatalf("初始 result_class 应为空, got %q", got.ResultClass)
	}

	// 参数校验
	if _, err := store.CreateScheduledTask("", "t", "d", ""); err == nil {
		t.Fatal("空 schedID 应报错")
	}
	if _, err := store.CreateScheduledTask("sched-abc", "  ", "d", ""); err == nil {
		t.Fatal("空 title 应报错")
	}
	if _, err := store.CreateScheduledTask("sched-abc", "t", "", ""); err == nil {
		t.Fatal("空 description 应报错")
	}
}

// TestSchedTaskNotInProjects 验证 sync_key 为空的定时任务不参与项目分组：
// task_projects 不生成无名项目；ListSummaries 按真实项目键精确匹配，不会取到它；
// 详情按 task_id 直达（无项目/用户过滤 = 对所有用户可见）。
func TestSchedTaskNotInProjects(t *testing.T) {
	store := newTestStore(t)
	ts := Tools(store, &fakeAccum{}, nil)

	// 普通项目任务 + 一条定时任务
	repo := initGitRepo(t, t.TempDir(), "git@example.com:user/repo.git")
	normal, err := store.CreateTask(repo, "普通任务", "d", "", false, false)
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	sched, err := store.CreateScheduledTask("sched-p", "定时任务", "d", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}

	// task_projects 只列出真实项目
	m := execTool(t, ts, "task_projects", `{}`)
	projects, _ := m["projects"].([]any)
	if len(projects) != 1 {
		t.Fatalf("应只有 1 个项目分组（定时任务不计入），got %d: %v", len(projects), m)
	}
	if p := projects[0].(map[string]any); p["sync_key"] == "" {
		t.Fatalf("项目分组出现空 sync_key: %v", p)
	}

	// 项目任务列表按 sync_key 精确匹配，定时任务不出现
	key, err := BelongKeyFor(repo)
	if err != nil {
		t.Fatalf("BelongKeyFor: %v", err)
	}
	list := store.ListSummaries(key)
	if len(list) != 1 || list[0].TaskID != normal {
		t.Fatalf("项目列表应只含普通任务, got %+v", list)
	}

	// 详情按 task_id 直达：sched_id / result_class 字段齐备（前端菱形着色与来源标记读这两列）
	d, _, _, err := store.Detail(sched)
	if err != nil {
		t.Fatalf("Detail: %v", err)
	}
	if d.SchedID != "sched-p" || d.ResultClass != "" {
		t.Fatalf("详情字段错误: sched_id=%q result_class=%q", d.SchedID, d.ResultClass)
	}
	// task_list 裸查询（sync_key='' 不过滤）能看到它，且带出 sched_id
	all := store.List("", time.Now().Unix()-720*3600)
	if len(all) != 2 {
		t.Fatalf("裸查询应返回 2 条, got %d", len(all))
	}
	found := false
	for _, it := range all {
		if it.TaskID == sched {
			found = true
			if it.SchedID != "sched-p" || !it.AutoAdvance {
				t.Fatalf("列表摘要字段错误: %+v", it)
			}
		}
	}
	if !found {
		t.Fatal("裸查询应包含定时任务")
	}
}

// TestSchedTaskResultClassAndStatus 验证结果色与状态读写：
// SetResultClass 按 task_id、SetResultClassBySched 按定义 ID（作用于该定义最新任务）、
// StatusOf 轻量读取、SetStatus 系统侧写状态（定时任务失败收尾置 done 用）。
func TestSchedTaskResultClassAndStatus(t *testing.T) {
	store := newTestStore(t)

	id, err := store.CreateScheduledTask("sched-r", "巡检", "d", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}

	// 结果色：三个保留值合法，其它值拒绝
	for _, c := range []string{ResultClassGreen, ResultClassYellow, ResultClassRed} {
		if err := store.SetResultClass(id, c); err != nil {
			t.Fatalf("SetResultClass(%q): %v", c, err)
		}
	}
	if err := store.SetResultClass(id, "sched-blue"); err == nil {
		t.Fatal("非法结果色应报错")
	}
	if err := store.SetResultClass("task-missing", ResultClassRed); err == nil {
		t.Fatal("不存在的 task 应报错")
	}
	status, class, err := store.StatusOf(id)
	if err != nil {
		t.Fatalf("StatusOf: %v", err)
	}
	if status != StatusPlanning || class != ResultClassRed {
		t.Fatalf("StatusOf 结果错误: status=%q class=%q", status, class)
	}
	if _, _, err := store.StatusOf("task-missing"); err == nil {
		t.Fatal("不存在的 task 应报错")
	}

	// 按定义 ID 写结果色：只作用于该定义最新的任务（重排会连续建多条）
	first, err := store.CreateScheduledTask("sched-multi", "巡检一", "d", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}
	second, err := store.CreateScheduledTask("sched-multi", "巡检二", "d", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}
	if err := store.SetResultClassBySched("sched-multi", ResultClassYellow); err != nil {
		t.Fatalf("SetResultClassBySched: %v", err)
	}
	if _, c, _ := store.StatusOf(second); c != ResultClassYellow {
		t.Fatalf("最新任务应被着色 yellow, got %q", c)
	}
	if _, c, _ := store.StatusOf(first); c != "" {
		t.Fatalf("较早任务不应被着色, got %q", c)
	}
	if err := store.SetResultClassBySched("sched-none", ResultClassRed); err == nil {
		t.Fatal("无对应任务的定义应报错")
	}

	// SetStatus：系统侧写状态（定时任务失败收尾置 done + 原因）
	if err := store.SetStatus(id, StatusOnhold, "自愈耗尽，待人工处理"); err != nil {
		t.Fatalf("SetStatus: %v", err)
	}
	got, err := store.getTask(id)
	if err != nil {
		t.Fatalf("getTask: %v", err)
	}
	if got.Status != StatusOnhold || !got.StatusReason.Valid ||
		got.StatusReason.String != "自愈耗尽，待人工处理" {
		t.Fatalf("状态写入错误: %+v", got)
	}
	if err := store.SetStatus(id, "paused", "x"); err == nil {
		t.Fatal("非法状态应报错")
	}
	if err := store.SetStatus("task-missing", StatusDone, ""); err == nil {
		t.Fatal("不存在的 task 应报错")
	}
}

// TestSchedStatusOneWay 验证系统侧写入的状态单向约束：
// StartScheduledTask 仅 planning（待执行/首发态）可推入 running；
// SetStatus 不得把终态（done/abandoned）与待人工处理（onhold）改写为其他状态。
func TestSchedStatusOneWay(t *testing.T) {
	store := newTestStore(t)

	id := mustCreateSched(t, store, "sched-a")
	if err := store.StartScheduledTask(id); err != nil {
		t.Fatalf("planning 应可推入 running: %v", err)
	}
	if err := store.StartScheduledTask(id); err == nil {
		t.Fatal("running 不得再次推入 running")
	}
	if err := store.SetStatus(id, StatusDone, ""); err != nil {
		t.Fatalf("running→done 应放行: %v", err)
	}
	if err := store.SetStatus(id, StatusRunning, ""); err == nil {
		t.Fatal("done 不得回退为 running（状态单向）")
	}
	if err := store.SetStatus(id, StatusOnhold, ""); err == nil {
		t.Fatal("done 不得改写为 onhold")
	}
	if err := store.SetStatus(id, StatusDone, "重复写同值"); err != nil {
		t.Fatalf("写同值应放行: %v", err)
	}

	id2 := mustCreateSched(t, store, "sched-b")
	if err := store.SetStatus(id2, StatusOnhold, "待人工处理"); err != nil {
		t.Fatalf("planning→onhold 应放行: %v", err)
	}
	if err := store.SetStatus(id2, StatusRunning, ""); err == nil {
		t.Fatal("onhold 不得回退为 running（状态单向）")
	}
	if err := store.SetStatus("task-none", StatusRunning, ""); err == nil {
		t.Fatal("不存在的 task 应报错")
	}
}

// mustCreateSched 建一条定时任务占位，失败即终止测试。
func mustCreateSched(t *testing.T, s *Store, schedID string) string {
	t.Helper()
	id, err := s.CreateScheduledTask(schedID, "占位", "等待调度", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask(%s): %v", schedID, err)
	}
	return id
}

// TestStartScheduledTask 验证调度器把占位任务推入执行：纯状态转移 planning→running、
// 清空 status_reason、不改写 description/constraints；任务不存在报错。
func TestStartScheduledTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id, err := store.CreateScheduledTask("sched-start", "服务巡检", "等待调度", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}
	if err := store.StartScheduledTask(id); err != nil {
		t.Fatalf("StartScheduledTask: %v", err)
	}
	got, err := store.getTask(id)
	if err != nil {
		t.Fatalf("getTask: %v", err)
	}
	if got.Status != StatusRunning {
		t.Fatalf("推入执行后状态应为 running, got %q", got.Status)
	}
	if got.Description != "等待调度" {
		t.Fatalf("description 不应被改写: %q", got.Description)
	}
	if got.Constraints != "" {
		t.Fatalf("constraints 不应被改写: %q", got.Constraints)
	}
	if got.StatusReason.Valid && got.StatusReason.String != "" {
		t.Fatalf("status_reason 应清空, got %q", got.StatusReason.String)
	}
	if err := store.StartScheduledTask("task-none"); err == nil {
		t.Fatal("不存在的任务应报错")
	}
}

// TestAlignWorkdirSkipsScheduledTask 定时任务不绑定项目（workdir 为空）：
// task_next_step / task_get 的 workdir 对齐必须直接放行，且绝不能用空串切换会话 home。
func TestAlignWorkdirSkipsScheduledTask(t *testing.T) {
	store, err := Open(filepath.Join(t.TempDir(), "tasks.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	id, err := store.CreateScheduledTask("sched-wd", "服务巡检", "检查服务", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}
	switched := false
	sc := &SessionCtx{Workdir: "/home/user/project", Implicit: false,
		SwitchWorkdir: func(string) error { switched = true; return nil }}
	if err := store.alignWorkdir(sc, id); err != nil {
		t.Fatalf("定时任务不应触发 workdir 对齐: %v", err)
	}
	if switched {
		t.Fatal("不得用空 workdir 切换会话 home")
	}
	if sc.Workdir != "/home/user/project" {
		t.Fatalf("会话 home 不应被改写, got %q", sc.Workdir)
	}
}
