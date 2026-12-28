package task

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeAccum 测试用 TaskAccum 桩，记录 Sink/Redirect/Finalize 调用。
type fakeAccum struct {
	sinked     []string
	redirSys   string
	redirAgent string
	redirCalls int
	finSys     string
	finCalls   int
	tailUser   string
	tailAsst   string
}

func (f *fakeAccum) Sink(taskID string) []string { return f.sinked }

func (f *fakeAccum) Redirect(taskSys, agent string) error {
	f.redirSys, f.redirAgent = taskSys, agent
	f.redirCalls++
	return nil
}

func (f *fakeAccum) TailExchange() (string, string) { return f.tailUser, f.tailAsst }

func (f *fakeAccum) Finalize(taskSys string) error {
	f.finSys = taskSys
	f.finCalls++
	return nil
}

// newTestStore 在临时目录打开 tasks.db。
// newTestStore 在临时目录打开 tasks.db。
func newTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

// execTool 按名称执行工具并把首个 text part 解析为 JSON map。
func execTool(t *testing.T, ts []*tool.Tool, name, args string) map[string]any {
	t.Helper()
	for _, tl := range ts {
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

// stepMap 从 current_step 取字段。
func stepMap(t *testing.T, m map[string]any) map[string]any {
	t.Helper()
	cs, ok := m["current_step"].(map[string]any)
	if !ok {
		t.Fatalf("current_step 不是对象: %v", m["current_step"])
	}
	return cs
}

// asMap 把 store 方法返回的 any 断言为 map。
func asMap(t *testing.T, v any) map[string]any {
	t.Helper()
	buf, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal 响应失败: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(buf, &m); err != nil {
		t.Fatalf("unmarshal 响应失败: %v", err)
	}
	return m
}

// mustNext 调用 taskNextStep，出错即 fail。
func mustNext(t *testing.T, s *Store, id string, prev int, result string) any {
	t.Helper()
	v, err := s.taskNextStep(id, prev, result)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// newTaskFor 测试辅助：直接建任务（绕过 task_new 的 git 派生）。
func newTaskFor(t *testing.T, s *Store) string {
	t.Helper()
	id := newID("task-")
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, title, description, status)
		VALUES (?, 'test-key', '测试任务', '测试描述', ?)`, id, StatusPlanning)
	return id
}

// newTestCtx 测试用会话上下文：workdir 校验恒放行（生产由 serve 注入 fs_root 判定），
// 系统任务授权恒成功（生产由 serve 注入数据目录 AddRWPath）。
func newTestCtx(workdir string) *SessionCtx {
	return &SessionCtx{
		Workdir:              workdir,
		WorkdirValidator:     func(string) error { return nil },
		EnsureSystemTaskAuth: func() error { return nil },
	}
}

func TestTaskNew(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	ts := Tools(s, &fakeAccum{}, newTestCtx(dir))
	m := execTool(t, ts, "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"标题","description":"描述"}`, dir))
	if m["ok"] != true {
		t.Fatalf("expected ok, got %v", m)
	}
	if m["status"] != StatusPlanning {
		t.Fatalf("expected planning, got %v", m["status"])
	}
	id, _ := m["task_id"].(string)
	if id == "" {
		t.Fatal("task_id 为空")
	}
	// workdir 不存在 → ok:false（不得静默 Abs 兜底）
	m = execTool(t, ts, "task_new",
		`{"workdir":"/no/such/dir","title":"x","description":"y"}`)
	if m["ok"] == true {
		t.Fatal("workdir 不存在应报错")
	}
	// workdir 为相对路径 → ok:false
	m = execTool(t, ts, "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"x","description":"y"}`, filepath.Base(dir)))
	if m["ok"] == true {
		t.Fatal("相对路径 workdir 应报错")
	}
	// 缺 description → ok:false
	m = execTool(t, ts, "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"x"}`, dir))
	if m["ok"] == true {
		t.Fatal("缺 description 应报错")
	}
}

// TestTaskNewWorkdirValidator 校验器放行/拒绝：拒绝时库里不得新增行。
func TestTaskNewWorkdirValidator(t *testing.T) {
	s := newTestStore(t)
	dir := t.TempDir()
	// 拒绝：返回 ok:false 且无新增行
	sc := &SessionCtx{Workdir: dir, WorkdirValidator: func(string) error {
		return errors.New("路径超出允许的根目录范围")
	}}
	m := execTool(t, Tools(s, &fakeAccum{}, sc), "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"标题","description":"描述"}`, dir))
	if m["ok"] == true || !strings.Contains(m["error"].(string), "超出允许的根目录范围") {
		t.Fatalf("校验器拒绝时应报错: %v", m)
	}
	if n := dbop.QueryRow(s.db, `SELECT COUNT(*) AS c FROM tasks`).Int("c"); n != 0 {
		t.Fatalf("拒绝后库里不应新增任务: %d", n)
	}
	// 放行：创建成功
	m = execTool(t, Tools(s, &fakeAccum{}, newTestCtx(dir)), "task_new",
		fmt.Sprintf(`{"workdir":%q,"title":"标题","description":"描述"}`, dir))
	if m["ok"] != true {
		t.Fatalf("校验器放行时应创建成功: %v", m)
	}
}

func TestTaskPlan(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, nil)
	id := newTaskFor(t, s)
	// 顶层写两个步骤
	m := execTool(t, ts, "task_plan", `{"task_id":"`+id+`","steps":[
		{"title":"s1","description":"d1"},
		{"title":"s2","description":"d2","constraints":"c2"}]}`)
	if m["ok"] != true || m["added"].(float64) != 2 {
		t.Fatalf("task_plan 失败: %v", m)
	}
	steps := s.getSteps(id)
	if len(steps) != 2 || steps[0].Status != StepPending || steps[1].Position != 2 {
		t.Fatalf("步骤写入不符: %+v", steps)
	}
	// 重写顶层：planning 期未执行步骤物理删除 + 追加
	m = execTool(t, ts, "task_plan", `{"task_id":"`+id+`","steps":[
		{"title":"s3","description":"d3"}]}`)
	if m["discarded"].(float64) != 2 || m["added"].(float64) != 1 {
		t.Fatalf("重写语义不符: %v", m)
	}
	steps = s.getSteps(id)
	if len(steps) != 1 || steps[0].Title != "s3" || steps[0].Position != 1 {
		t.Fatalf("planning 重写应物理删除旧步骤并追加: %+v", steps)
	}
	// 空 steps → 报错
	m = execTool(t, ts, "task_plan", `{"task_id":"`+id+`","steps":[]}`)
	if m["ok"] == true {
		t.Fatal("空 steps 应报错")
	}
	// parent_step 不存在 → 报错
	m = execTool(t, ts, "task_plan", `{"task_id":"`+id+`","parent_step":"nope","steps":[
		{"title":"x","description":"y"}]}`)
	if m["ok"] == true {
		t.Fatal("parent_step 不存在应报错")
	}
}

func TestTaskPlanParentStatusGuard(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	// 父步骤 + 子步骤
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('p1', ?, NULL, 1, '父', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('c1', ?, 'p1', 1, '子', 'd', 0)`, id)
	// 父状态 0：允许加子步骤
	if _, err := s.taskPlan(id, "p1", []map[string]string{{"title": "n", "description": "d"}}); err != nil {
		t.Fatalf("父状态 0 应允许: %v", err)
	}
	// 父状态 2：禁止
	dbop.Exec(s.db, `UPDATE task_steps SET status=2 WHERE step_id='p1'`)
	if _, err := s.taskPlan(id, "p1", []map[string]string{{"title": "n", "description": "d"}}); err == nil {
		t.Fatal("父状态 2 应禁止加子步骤")
	}
}

func TestTaskNextStepLifecycle(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	// 结构：s1(叶子) / s2(父: c1, c2) / s3(叶子)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, constraints, status) VALUES ('s1', ?, NULL, 1, 's1', 'd', '必做', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s2', ?, NULL, 2, 's2', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('c1', ?, 's2', 1, 'c1', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('c2', ?, 's2', 2, 'c2', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s3', ?, NULL, 3, 's3', 'd', 0)`, id)

	// 开工：planning → running，第一个叶子 s1 置 1
	m := asMap(t, mustNext(t, s, id, 0, ""))
	if m["task_status"] != StatusRunning || stepMap(t, m)["step_id"] != "s1" {
		t.Fatalf("开工不符: %v", m)
	}
	// current_step 含 description/constraints（新行为：定位模式即可见当前步要做什么）
	if cs := stepMap(t, m); cs["description"] != "d" || cs["constraints"] != "必做" {
		t.Fatalf("current_step 应含 description/constraints: %v", cs)
	}
	// 父状态派生：s2 无子执行中，保持 0
	if st := stepStatus(s, "s2"); st != StepPending {
		t.Fatalf("s2 应保持 0: %d", st)
	}
	// 汇报 s1 成功 → 转向 c1，s2 变 1（第一个子步骤执行中）
	m = asMap(t, mustNext(t, s, id, StepSuccess, "s1 完成"))
	if stepMap(t, m)["step_id"] != "c1" {
		t.Fatalf("应转向 c1: %v", m)
	}
	if st := stepStatus(s, "s2"); st != StepRunning {
		t.Fatalf("s2 应派生为 1: %d", st)
	}
	// 汇报 c1 成功 → 转向 c2；s2 保持 1（还有子执行中）
	m = asMap(t, mustNext(t, s, id, StepSuccess, "c1 完成"))
	if stepMap(t, m)["step_id"] != "c2" {
		t.Fatalf("应转向 c2: %v", m)
	}
	// 汇报模式同样带 description/constraints（c2 无 constraints 时输出空串，字段不省略）
	if cs := stepMap(t, m); cs["description"] != "d" || cs["constraints"] != "" {
		t.Fatalf("current_step 应含 description/constraints: %v", cs)
	}
	// 汇报 c2 失败 → s2 = 最后子步骤状态 = 3；转向 s3
	m = asMap(t, mustNext(t, s, id, StepFailed, "c2 失败"))
	if stepMap(t, m)["step_id"] != "s3" {
		t.Fatalf("应转向 s3: %v", m)
	}
	if st := stepStatus(s, "s2"); st != StepFailed {
		t.Fatalf("s2 应派生为 3（最后子步骤失败）: %d", st)
	}
	// 汇报 s3 成功 → 全部完成，current_step = null
	m = asMap(t, mustNext(t, s, id, StepSuccess, "s3 完成"))
	if m["current_step"] != nil {
		t.Fatalf("全部完成应 current_step=null: %v", m)
	}
	// 此时标 done 应通过（含失败步骤 c2）
	if _, err := s.taskUpdate(id, StatusDone, "", "", "", "", nil); err != nil {
		t.Fatalf("done 应通过: %v", err)
	}
}

func TestTaskNextStepAppendWhileRunning(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s1', ?, NULL, 1, 's1', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s2', ?, NULL, 2, 's2', 'd', 0)`, id)
	// 开工 → s1
	if _, err := s.taskNextStep(id, 0, ""); err != nil {
		t.Fatal(err)
	}
	// 执行中追加 s3
	if _, err := s.taskPlan(id, "", []map[string]string{{"title": "s3", "description": "d"}}); err != nil {
		t.Fatal(err)
	}
	// s1 完成 → 转向 s3（追加的），而非 s2
	m := asMap(t, mustNext(t, s, id, StepSuccess, "s1 完成"))
	if stepMap(t, m)["title"] != "s3" {
		t.Fatalf("执行中追加后应转向 s3: %v", m)
	}
}

func TestTaskNextStepValidation(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	// planning 无步骤：开工报错
	if _, err := s.taskNextStep(id, 0, ""); err == nil {
		t.Fatal("无步骤开工应报错")
	}
	// planning 直接汇报：报错（未开工）
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s1', ?, NULL, 1, 's1', 'd', 0)`, id)
	if _, err := s.taskNextStep(id, StepSuccess, "r"); err == nil {
		t.Fatal("planning 汇报应报错")
	}
	// prev_result 缺失
	if _, err := s.taskNextStep(id, StepSuccess, " "); err == nil {
		t.Fatal("prev_result 空应报错")
	}
	// prev_status 非法
	if _, err := s.taskNextStep(id, 5, "r"); err == nil {
		t.Fatal("prev_status=5 应报错")
	}
	// 开工后：onhold → 恢复
	if _, err := s.taskNextStep(id, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskUpdate(id, StatusOnhold, "等用户决策", "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	m := asMap(t, mustNext(t, s, id, 0, ""))
	if m["task_status"] != StatusRunning || stepMap(t, m)["step_id"] != "s1" {
		t.Fatalf("onhold 恢复不符: %v", m)
	}
	// running 查询：返回当前步骤，不改变状态
	m = asMap(t, mustNext(t, s, id, 0, ""))
	if stepMap(t, m)["step_id"] != "s1" {
		t.Fatalf("running 查询不符: %v", m)
	}
}

func TestTaskGet(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, nil)
	id := newTaskFor(t, s)
	// 补充 constraints + status_reason（含 markdown 原文，验证原文透传）
	dbop.Exec(s.db, `UPDATE tasks SET constraints=?, status_reason=? WHERE task_id=?`,
		"约束 **加粗** `code`", "等待用户确认", id)
	// 一个已执行步骤 + 一个执行中步骤（running 叶子）
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status, result) VALUES ('s1', ?, NULL, 1, '步骤一', 'd', 2, '已完成')`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s2', ?, NULL, 2, '步骤二', 'd', 1)`, id)
	// 父步骤 s3（含子步骤 c1 成功 / c2 未执行），验证 steps 树形嵌套 + omitempty
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s3', ?, NULL, 3, '步骤三', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status, result) VALUES ('c1', ?, 's3', 1, '子步骤一', 'd', 2, '子完成')`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('c2', ?, 's3', 2, '子步骤二', 'd', 0)`, id)
	m := execTool(t, ts, "task_get", `{"task_id":"`+id+`"}`)
	if m["ok"] != true {
		t.Fatalf("task_get 失败: %v", m)
	}
	// 平铺字段原文透传
	if m["title"] != "测试任务" || m["description"] != "测试描述" || m["status"] != StatusPlanning {
		t.Fatalf("平铺字段不符: %v", m)
	}
	if m["constraints"] != "约束 **加粗** `code`" {
		t.Fatalf("constraints 应原文透传: %v", m["constraints"])
	}
	if m["status_reason"] != "等待用户确认" {
		t.Fatalf("status_reason 应透传: %v", m["status_reason"])
	}
	// current_step_id 指向执行中叶子
	if m["current_step_id"] != "s2" {
		t.Fatalf("current_step_id 应为 s2: %v", m["current_step_id"])
	}
	// 默认不返回 steps 树（隐藏参数解锁前不可见）
	if _, has := m["steps"]; has {
		t.Fatalf("默认 task_get 不应返回 steps 树: %v", m)
	}

	// steps=true 解锁：树形嵌套（无 position/parent_step，result/steps 均 omitempty）
	m = execTool(t, ts, "task_get", `{"task_id":"`+id+`","steps":true}`)
	if m["ok"] != true {
		t.Fatalf("task_get(steps=true) 失败: %v", m)
	}
	steps, ok := m["steps"].([]any)
	if !ok {
		t.Fatalf("steps 应为数组: %v", m["steps"])
	}
	if len(steps) != 3 {
		t.Fatalf("steps 长度应为 3（s1/s2/s3）: %v", steps)
	}
	// s1：status=2（成功），result='已完成'；叶子，无 steps
	s1 := steps[0].(map[string]any)
	if s1["step_id"] != "s1" || s1["status"].(float64) != 2 || s1["result"] != "已完成" {
		t.Fatalf("s1 字段不符: %v", s1)
	}
	if _, has := s1["position"]; has {
		t.Fatalf("s1 不应暴露 position: %v", s1)
	}
	if _, has := s1["parent_step"]; has {
		t.Fatalf("s1 不应暴露 parent_step: %v", s1)
	}
	if _, has := s1["steps"]; has {
		t.Fatalf("s1 叶子 steps 字段不应出现: %v", s1)
	}
	// s2：status=1（执行中），无 result；叶子，无 steps
	s2 := steps[1].(map[string]any)
	if s2["step_id"] != "s2" || s2["status"].(float64) != 1 {
		t.Fatalf("s2 字段不符: %v", s2)
	}
	if _, has := s2["result"]; has {
		t.Fatalf("s2 result 为空时字段不应出现: %v", s2)
	}
	if _, has := s2["steps"]; has {
		t.Fatalf("s2 叶子 steps 字段不应出现: %v", s2)
	}
	// s3：status=0（未执行），有 steps 嵌套
	s3 := steps[2].(map[string]any)
	if s3["step_id"] != "s3" || s3["status"].(float64) != 0 {
		t.Fatalf("s3 字段不符: %v", s3)
	}
	if _, has := s3["result"]; has {
		t.Fatalf("s3 result 为空时字段不应出现: %v", s3)
	}
	kids, ok := s3["steps"].([]any)
	if !ok || len(kids) != 2 {
		t.Fatalf("s3 应有 2 个子步骤: %v", s3["steps"])
	}
	// c1：status=2，result='子完成'；叶子，无 steps
	c1 := kids[0].(map[string]any)
	if c1["step_id"] != "c1" || c1["status"].(float64) != 2 || c1["result"] != "子完成" {
		t.Fatalf("c1 字段不符: %v", c1)
	}
	if _, has := c1["steps"]; has {
		t.Fatalf("c1 叶子 steps 字段不应出现: %v", c1)
	}
	// c2：status=0，无 result；叶子，无 steps
	c2 := kids[1].(map[string]any)
	if c2["step_id"] != "c2" || c2["status"].(float64) != 0 {
		t.Fatalf("c2 字段不符: %v", c2)
	}
	if _, has := c2["result"]; has {
		t.Fatalf("c2 result 为空时字段不应出现: %v", c2)
	}
	if _, has := c2["steps"]; has {
		t.Fatalf("c2 叶子 steps 字段不应出现: %v", c2)
	}
	// 无步骤任务：steps 字段应不出现
	emptyID := newTaskFor(t, s)
	emptyM := execTool(t, ts, "task_get", `{"task_id":"`+emptyID+`"}`)
	if emptyM["ok"] != true {
		t.Fatalf("无步骤任务 task_get 失败: %v", emptyM)
	}
	if _, has := emptyM["steps"]; has {
		t.Fatalf("无步骤任务不应有 steps 字段: %v", emptyM)
	}
	// 无步骤任务 + steps=true：steps 字段同样不出现（omitempty）
	emptyM = execTool(t, ts, "task_get", `{"task_id":"`+emptyID+`","steps":true}`)
	if emptyM["ok"] != true {
		t.Fatalf("无步骤任务 task_get(steps=true) 失败: %v", emptyM)
	}
	if _, has := emptyM["steps"]; has {
		t.Fatalf("无步骤任务 steps=true 也不应有 steps 字段: %v", emptyM)
	}
	// 不存在的任务
	m = execTool(t, ts, "task_get", `{"task_id":"nope"}`)
	if m["ok"] == true {
		t.Fatal("不存在的任务应报错")
	}
}

func TestTaskUpdateTransitions(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	// 字段编辑与状态转移组合提交：随转移一并写入
	adv := true
	if _, err := s.taskUpdate(id, StatusAbandoned, "放弃", "", "", "", &adv); err != nil {
		t.Fatalf("组合提交应合法: %v", err)
	}
	if t2, err := s.getTask(id); err != nil || !t2.AutoAdvance {
		t.Fatalf("组合提交后 auto_advance 应已生效: %v %v", t2, err)
	}
	id = newTaskFor(t, s)
	// planning → running 非法
	if _, err := s.taskUpdate(id, StatusDone, "", "", "", "", nil); err == nil {
		t.Fatal("planning→done 应非法")
	}
	// planning → abandoned（reason 必填）
	if _, err := s.taskUpdate(id, StatusAbandoned, "", "", "", "", nil); err == nil {
		t.Fatal("abandoned 缺 reason 应报错")
	}
	if _, err := s.taskUpdate(id, StatusAbandoned, "放弃", "", "", "", nil); err != nil {
		t.Fatalf("planning→abandoned 应合法: %v", err)
	}
	// 终态不可再改
	if _, err := s.taskUpdate(id, StatusRunning, "复活", "", "", "", nil); err == nil {
		t.Fatal("终态应不可改")
	}
	// running 的转移
	id2 := newTaskFor(t, s)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s1', ?, NULL, 1, 's1', 'd', 0)`, id2)
	if _, err := s.taskNextStep(id2, 0, ""); err != nil {
		t.Fatal(err)
	}
	// running → onhold → abandoned
	if _, err := s.taskUpdate(id2, StatusOnhold, "暂缓", "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskUpdate(id2, StatusAbandoned, "放弃", "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	// 终态不可再改
	if _, err := s.taskUpdate(id2, StatusDone, "", "", "", "", nil); err == nil {
		t.Fatal("终态应不可改")
	}
	// onhold → done 非法（矩阵：done 仅 running 可达）
	id3 := newTaskFor(t, s)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s9', ?, NULL, 1, 's1', 'd', 0)`, id3)
	if _, err := s.taskNextStep(id3, 0, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskUpdate(id3, StatusOnhold, "暂缓", "", "", "", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := s.taskUpdate(id3, StatusDone, "", "", "", "", nil); err == nil {
		t.Fatal("onhold→done 应非法")
	}
}

func TestNormalizeGitURL(t *testing.T) {
	cases := []struct{ in, want string }{
		{"git@github.com:owner/repo.git", "github.com/owner/repo"},
		{"ssh://git@gitlab.com:2222/owner/repo.git", "gitlab.com:2222/owner/repo"},
		{"https://github.com/owner/repo.git", "github.com/owner/repo"},
		{"https://user@bitbucket.org:8443/owner/repo", "bitbucket.org:8443/owner/repo"},
		{"https://user@bitbucket.org:8443/owner/repo", "bitbucket.org:8443/owner/repo"},
		{"go.xrfang.cn:git/bty.git", "go.xrfang.cn/git/bty"},
	}
	for _, c := range cases {
		got, ok := normalizeGitURL(c.in)
		if !ok || got != c.want {
			t.Errorf("normalizeGitURL(%q) = %q,%v; want %q", c.in, got, ok, c.want)
		}
	}
	if _, ok := normalizeGitURL("not-a-url"); ok {
		t.Error("无法解析的 URL 应返回 false")
	}
}

// stepStatus 查询单个步骤状态。
func stepStatus(s *Store, stepID string) int {
	rec := dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE step_id=?`, stepID)
	return int(rec.Int("status"))
}

func TestTaskList(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, nil)
	// 造两个项目各一条任务（非 git 项目须为真实目录才能派生 sync_key）
	dir := t.TempDir()
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, title, description, status)
		VALUES (?, 'host/repo1#main', 'A', 'd', ?)`, newID("task-"), StatusPlanning)
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, title, description, status)
		VALUES (?, ?, 'B', 'd', ?)`, newID("task-"), dir, StatusRunning)

	// workdir 必填：缺省应报错
	m := execTool(t, ts, "task_list", `{}`)
	if m["ok"] == true {
		t.Fatalf("workdir 缺省应报错: %v", m)
	}

	// workdir 过滤（非 git 真实目录派生为绝对路径）
	m = execTool(t, ts, "task_list", fmt.Sprintf(`{"workdir":%q}`, dir))
	if m["ok"] != true {
		t.Fatalf("task_list 失败: %v", m)
	}
	tasks := m["tasks"].([]any)
	if len(tasks) != 1 {
		t.Fatalf("expected 1 task, got %d: %v", len(tasks), m)
	}
	if tasks[0].(map[string]any)["sync_key"] != dir {
		t.Fatalf("sync_key 不匹配: %v", tasks[0])
	}

	// workdir 不存在 → 报错，不得静默 Abs 兜底
	m = execTool(t, ts, "task_list", `{"workdir":"/tmp/no-such-proj-xyz"}`)
	if m["ok"] == true {
		t.Fatal("workdir 不存在应报错")
	}
}

func TestTaskListSince(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, nil)
	dir := t.TempDir()
	// 一条很久以前的任务（updated 回拨 30 天）
	id := newID("task-")
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, title, description, status, updated)
		VALUES (?, ?, 'old', 'd', ?, ?)`, id, dir, StatusDone, time.Now().Unix()-30*24*3600)
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, title, description, status)
		VALUES (?, ?, 'new', 'd', ?)`, newID("task-"), dir, StatusRunning)

	m := execTool(t, ts, "task_list", fmt.Sprintf(`{"workdir":%q,"since":"24h"}`, dir))
	if n := len(m["tasks"].([]any)); n != 1 {
		t.Fatalf("expected 1 recent task, got %d", n)
	}
	m = execTool(t, ts, "task_list", fmt.Sprintf(`{"workdir":%q,"since":"60d"}`, dir))
	if n := len(m["tasks"].([]any)); n != 2 {
		t.Fatalf("expected 2 tasks, got %d", n)
	}
	// 非法 since
	m = execTool(t, ts, "task_list", fmt.Sprintf(`{"workdir":%q,"since":"abc"}`, dir))
	if m["ok"] == true {
		t.Fatal("非法 since 应报错")
	}
}

func TestTaskProjects(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, nil)
	// 三个项目，repo1 两条；proj9 为非 git 真实目录
	dir := t.TempDir()
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, workdir, title, description, status)
		VALUES (?, 'host/repo1#main', '/home/x/repo1', 'A', 'd', ?)`, newID("task-"), StatusPlanning)
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, workdir, title, description, status)
		VALUES (?, 'host/repo1#main', '/home/x/repo1', 'B', 'd', ?)`, newID("task-"), StatusDone)
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, workdir, title, description, status)
		VALUES (?, 'host/repo2#dev', '/home/x/repo2', 'C', 'd', ?)`, newID("task-"), StatusRunning)
	dbop.Exec(s.db, `INSERT INTO tasks (task_id, sync_key, workdir, title, description, status)
		VALUES (?, ?, ?, 'D', 'd', ?)`, newID("task-"), dir, dir, StatusPlanning)

	m := execTool(t, ts, "task_projects", `{}`)
	if m["ok"] != true {
		t.Fatalf("task_projects 失败: %v", m)
	}
	projects, _ := m["projects"].([]any)
	if len(projects) != 3 {
		t.Fatalf("expected 3 projects, got %d: %v", len(projects), m)
	}
	// ORDER BY sync_key（ASCII）：/tmp/... < host/repo1#main < host/repo2#dev
	first := projects[0].(map[string]any)
	if first["workdir"] != dir {
		t.Fatalf("排序错误，第一项应为 %s: %v", dir, first)
	}
	last := projects[len(projects)-1].(map[string]any)
	if last["workdir"] != "/home/x/repo2" || num(last["task_count"]) != 1 {
		t.Fatalf("末项应为 /home/x/repo2（1 条）: %v", last)
	}
	mid := projects[1].(map[string]any)
	if mid["workdir"] != "/home/x/repo1" || num(mid["task_count"]) != 2 {
		t.Fatalf("repo1 应有 2 条任务: %v", mid)
	}
}

// num 把 JSON 数字/字符串统一转 float64（dbop 整数列经 JSON 序列化可能是字符串）。
func num(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		f, _ := strconv.ParseFloat(x, 64)
		return f
	}
	return 0
}

func TestSyncKeyForNoGit(t *testing.T) {
	// 非 git 但真实存在的目录：sync_key 为规范化绝对路径，同目录两次派生一致
	dir := t.TempDir()
	k1, err := SyncKeyFor(dir)
	if err != nil {
		t.Fatalf("合法目录不应报错: %v", err)
	}
	if k1 != dir {
		t.Fatalf("expected %s, got %s", dir, k1)
	}

	// 相对路径 / 不存在的目录：必须报错，不得静默 Abs 兜底
	if _, err := SyncKeyFor("git.sensethink.cn/cmeshpf/cmvp#main"); err == nil {
		t.Fatal("相对路径应报错")
	}
	if _, err := SyncKeyFor("/tmp/no-such-git-dir-xyz"); err == nil {
		t.Fatal("不存在的目录应报错")
	}
}
func TestTaskPlanWhileRunningKeepsHistory(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s1', ?, NULL, 1, 's1', 'd', 0)`, id)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s2', ?, NULL, 2, 's2', 'd', 0)`, id)
	// 开工 → s1 执行中，任务转 running
	if _, err := s.taskNextStep(id, 0, ""); err != nil {
		t.Fatal(err)
	}
	m, err := s.taskPlan(id, "", []map[string]string{{"title": "s3", "description": "d"}})
	if err != nil {
		t.Fatal(err)
	}
	if mm := m.(map[string]any); mm["discarded"].(int64) != 1 || mm["added"].(int) != 1 {
		t.Fatalf("running 重写语义不符: %v", mm)
	}
	steps := s.getSteps(id)
	if len(steps) != 3 {
		t.Fatalf("running 重写应保留废弃记录: %+v", steps)
	}
	for _, st := range steps {
		if st.Title == "s2" && st.Status != StepDiscard {
			t.Fatalf("s2 应标废弃: %+v", st)
		}
	}
}

// TestTaskDoc 附加文档写入：新建、覆盖、归属校验、终态禁写、清单与单篇读取。
func TestTaskDoc(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, newTestCtx("/tmp"))
	m := execTool(t, ts, "task_new", `{"workdir":"/tmp","title":"T","description":"D"}`)
	id, _ := m["task_id"].(string)

	// 缺 title → 报错
	m = execTool(t, ts, "task_doc", `{"task_id":"`+id+`","content":"c"}`)
	if m["ok"] == true {
		t.Fatal("新建缺 title 应报错")
	}
	// 新建
	m = execTool(t, ts, "task_doc",
		`{"task_id":"`+id+`","title":"文档一","content":"第一版"}`)
	if m["ok"] != true || m["created"] != true {
		t.Fatalf("新建失败: %v", m)
	}
	doc1, _ := m["doc_id"].(string)
	// 覆盖（可同时改 title）
	m = execTool(t, ts, "task_doc",
		`{"task_id":"`+id+`","doc_id":"`+doc1+`","title":"改名","content":"第二版"}`)
	if m["ok"] != true || m["created"] != false {
		t.Fatalf("覆盖失败: %v", m)
	}
	// task_get 单篇读取
	m = execTool(t, ts, "task_get", `{"task_id":"`+id+`","doc_id":"`+doc1+`"}`)
	if m["title"] != "改名" || m["content"] != "第二版" {
		t.Fatalf("单篇读取不符: %v", m)
	}
	// task_get 默认返回清单（不含正文）
	m = execTool(t, ts, "task_get", `{"task_id":"`+id+`"}`)
	docs, _ := m["docs"].([]any)
	if len(docs) != 1 {
		t.Fatalf("清单应有 1 篇: %v", m["docs"])
	}
	// 跨任务 doc_id → 拒绝
	m2 := execTool(t, ts, "task_new", `{"workdir":"/tmp","title":"T2","description":"D2"}`)
	id2, _ := m2["task_id"].(string)
	m = execTool(t, ts, "task_get", `{"task_id":"`+id2+`","doc_id":"`+doc1+`"}`)
	if m["ok"] == true {
		t.Fatal("跨任务读取应报错")
	}
	// 终态禁写
	execTool(t, ts, "task_update", `{"task_id":"`+id2+`","status":"abandoned","reason":"放弃"}`)
	m = execTool(t, ts, "task_doc", `{"task_id":"`+id2+`","title":"x","content":"c"}`)
	if m["ok"] == true {
		t.Fatal("终态任务应禁写")
	}
}

// TestTaskUpdateFields task_update 字段编辑规则。
func TestTaskUpdateFields(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, newTestCtx("/tmp"))
	m := execTool(t, ts, "task_new",
		`{"workdir":"/tmp","title":"旧标题","description":"旧描述","constraints":"旧约束"}`)
	id, _ := m["task_id"].(string)

	// 全缺省 → 无操作
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`"}`)
	if m["ok"] == true {
		t.Fatal("全缺省应报无操作")
	}
	// planning 期可改 title
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","title":"新标题","description":"新描述"}`)
	if m["ok"] != true {
		t.Fatalf("planning 编辑应成功: %v", m)
	}
	// 校验落库
	tk, err := s.getTask(id)
	if err != nil || tk.Title != "新标题" || tk.Description != "新描述" {
		t.Fatalf("字段未更新: %+v %v", tk, err)
	}
	// 推进到 running：task_new → 无步骤，先建步骤
	execTool(t, ts, "task_plan", `{"task_id":"`+id+`","steps":[{"title":"s","description":"d"}]}`)
	execTool(t, ts, "task_next_step", `{"task_id":"`+id+`"}`)
	// running 期不可改 title，可改 description
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","title":"再改"}`)
	if m["ok"] == true {
		t.Fatal("running 期改 title 应报错")
	}
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","constraints":"运行期约束"}`)
	if m["ok"] != true {
		t.Fatalf("running 期改 constraints 应成功: %v", m)
	}
	// 终态全禁
	execTool(t, ts, "task_update", `{"task_id":"`+id+`","status":"abandoned","reason":"放弃"}`)
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","description":"x"}`)
	if m["ok"] == true {
		t.Fatal("终态应禁改")
	}
}

// TestTaskUpdateSystemTask 系统任务（system=1 / sched_id 非空）禁止 LLM 改 description/constraints。
func TestTaskUpdateSystemTask(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, newTestCtx("/tmp"))
	id, err := s.CreateScheduledTask("sched-x", "巡检", "系统写入的描述", "无人值守")
	if err != nil {
		t.Fatal(err)
	}
	m := execTool(t, ts, "task_update", `{"task_id":"`+id+`","description":"LLM 改的"}`)
	if m["ok"] == true {
		t.Fatal("系统任务改 description 应报错")
	}
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","constraints":"LLM 改的"}`)
	if m["ok"] == true {
		t.Fatal("系统任务改 constraints 应报错")
	}
	// 状态转移不受限
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","status":"abandoned","reason":"放弃"}`)
	if m["ok"] != true {
		t.Fatalf("系统任务状态转移应成功: %v", m)
	}
}

// TestTaskDocsPurge 终态任务清理时级联删除附加文档。
func TestTaskDocsPurge(t *testing.T) {
	s := newTestStore(t)
	ts := Tools(s, &fakeAccum{}, newTestCtx("/tmp"))
	m := execTool(t, ts, "task_new", `{"workdir":"/tmp","title":"T","description":"D"}`)
	id, _ := m["task_id"].(string)
	execTool(t, ts, "task_doc", `{"task_id":"`+id+`","title":"doc","content":"c"}`)
	execTool(t, ts, "task_update", `{"task_id":"`+id+`","status":"abandoned","reason":"放弃"}`)
	// 已无 updated 触发器，updated 由 UPDATE 语句显式写入；睡眠保证 updated 严格早于 PurgeExpired 取到的 now
	time.Sleep(1100 * time.Millisecond) // datetime 精度为秒，确保 updated 严格早于 now
	if n := s.PurgeExpired(0); n != 1 {
		t.Fatalf("应清理 1 条，实际 %d", n)
	}
	var cnt int
	rec := dbop.QueryRow(s.db, `SELECT COUNT(*) AS c FROM task_docs WHERE task_id=?`, id)
	cnt = int(rec.Int("c"))
	if cnt != 0 {
		t.Fatalf("附加文档应级联删除，剩余 %d", cnt)
	}
}

func TestTaskNextStepRedirect(t *testing.T) {
	s := newTestStore(t)
	acc := &fakeAccum{sinked: []string{"b.go", "a.go"}}
	ts := Tools(s, acc, nil)
	id := newTaskFor(t, s)
	execTool(t, ts, "task_plan", `{"task_id":"`+id+`","steps":[
		{"title":"s1","description":"d1"},
		{"title":"s2","description":"d2","constraints":"c2"}]}`)
	// 铁律：计划写完不重定向（只有 task_next_step 允许切换上下文），
	// 停点纪律由工作规范承担；返回体的 awaiting_approval 仅作事实记录
	if acc.redirCalls != 0 {
		t.Fatalf("task_plan 不得重定向: redirCalls=%d", acc.redirCalls)
	}
	// 定位模式：同样触发 Redirect（与汇报模式统一语义）
	acc.tailUser, acc.tailAsst = "下一步讨论装载接口", "我的建议是先讨论后实现"
	m := execTool(t, ts, "task_next_step", `{"task_id":"`+id+`"}`)
	if m["ok"] != true || acc.redirCalls != 1 {
		t.Fatalf("定位模式应重定向: ok=%v redirCalls=%d", m["ok"], acc.redirCalls)
	}
	// 切换前对话末尾应注入全景末尾
	for _, want := range []string{"### 切换前对话末尾（背景参考，非新指令）",
		"[user] 下一步讨论装载接口", "[assistant] 我的建议是先讨论后实现"} {
		if !strings.Contains(acc.redirSys, want) {
			t.Fatalf("redirSys 缺 %q", want)
		}
	}
	// 返回体兜底携带推进模式
	if m["auto_advance"] != false ||
		!strings.Contains(m["推进提醒"].(string), "auto_advance=0") {
		t.Fatalf("定位模式返回体应携带推进模式兜底: %v", m)
	}
	// 汇报模式：再次 Redirect
	m = execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_status":2,"prev_result":"完成"}`)
	if m["ok"] != true || acc.redirCalls != 2 {
		t.Fatalf("汇报模式应重定向: ok=%v redirCalls=%d", m["ok"], acc.redirCalls)
	}
	// agent 消息：仅任务定位（步骤全景已迁入 system）
	if !strings.Contains(acc.redirAgent, "task_id: "+id) {
		t.Fatalf("agent 消息缺 task_id: %q", acc.redirAgent)
	}
	// taskSys：任务段落 + 当前步骤全量详情 + 上一步结果 + 步骤清单 + 沉淀段落
	for _, want := range []string{"测试描述", "### 当前步骤", "【当前】s2", "d2", "c2",
		"### 上一步结果", "完成", "[成功] s1", "### 涉及文件与命令", "a.go", "b.go"} {
		if !strings.Contains(acc.redirSys, want) {
			t.Fatalf("taskSys 缺 %q: %q", want, acc.redirSys)
		}
	}
	// 沉淀落库：union 后排序
	rec := dbop.QueryRow(s.db, `SELECT tool_calls FROM tasks WHERE task_id=?`, id)
	var got []string
	if err := json.Unmarshal([]byte(rec.Str("tool_calls")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a.go" || got[1] != "b.go" {
		t.Fatalf("落库沉淀错误: %v", got)
	}
}

func TestMergeToolCallsUnion(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	// 库中已有历史沉淀（跨 session 保留场景）
	dbop.Exec(s.db, `UPDATE tasks SET tool_calls=? WHERE task_id=?`, `["old.go"]`, id)
	s.mergeToolCalls(id, []string{"new.go", "old.go"})
	rec := dbop.QueryRow(s.db, `SELECT tool_calls FROM tasks WHERE task_id=?`, id)
	var got []string
	if err := json.Unmarshal([]byte(rec.Str("tool_calls")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "new.go" || got[1] != "old.go" {
		t.Fatalf("union 合并错误: %v", got)
	}
}

func TestTaskUpdateTerminalFinalize(t *testing.T) {
	s := newTestStore(t)
	acc := &fakeAccum{}
	ts := Tools(s, acc, nil)
	id := newTaskFor(t, s)
	// 纯字段编辑 / 非终态转移：不挂起完结
	execTool(t, ts, "task_update", `{"task_id":"`+id+`","description":"改描述"}`)
	m := execTool(t, ts, "task_update", `{"task_id":"`+id+`","status":"onhold","reason":"暂停"}`)
	if m["ok"] != true || acc.finCalls != 0 {
		t.Fatalf("非终态转移不应挂起完结: ok=%v finCalls=%d", m["ok"], acc.finCalls)
	}
	// 终态转移：挂起完结段落（含 id/标题/终态），状态本身已生效
	m = execTool(t, ts, "task_update", `{"task_id":"`+id+`","status":"abandoned","reason":"不再需要"}`)
	if m["ok"] != true || acc.finCalls != 1 {
		t.Fatalf("终态转移应挂起完结: %v finCalls=%d", m, acc.finCalls)
	}
	if !strings.Contains(acc.finSys, id) || !strings.Contains(acc.finSys, "测试任务") ||
		!strings.Contains(acc.finSys, "abandoned") {
		t.Fatalf("完结段落缺 id/标题/终态: %q", acc.finSys)
	}
}

// 汇报模式下无执行中叶子（父步骤为非叶聚合器）时的自愈行为。
func TestTaskNextStepReportHeal(t *testing.T) {
	s := newTestStore(t)
	acc := &fakeAccum{}
	ts := Tools(s, acc, nil)
	// 任务开工：单一叶子 p 置执行中
	id := newTaskFor(t, s)
	// 计划阶段不参与重定向计数（计划写完本身会重定向，见 TestTaskNextStepRedirect）
	execTool(t, Tools(s, nil, nil), "task_plan", `{"task_id":"`+id+`","steps":[{"title":"p","description":"dp"}]}`)
	m := execTool(t, ts, "task_next_step", `{"task_id":"`+id+`"}`)
	pid := m["current_step"].(map[string]any)["step_id"].(string)
	// 向 running 父步骤追加子步骤：父变非叶聚合器，子全 pending
	execTool(t, ts, "task_plan", `{"task_id":"`+id+`","parent_step":"`+pid+`","steps":[
		{"title":"c1","description":"d1"},{"title":"c2","description":"d2"}]}`)
	// 汇报模式：自愈到第一个未执行子步骤，而非报"没有执行中的步骤"
	m = execTool(t, ts, "task_next_step",
		`{"task_id":"`+id+`","prev_status":2,"prev_result":"父步骤被拆分为子步骤"}`)
	if m["ok"] != true || acc.redirCalls != 2 {
		t.Fatalf("汇报模式应自愈并重定向: %v redirCalls=%d", m, acc.redirCalls)
	}
	if !strings.Contains(acc.redirSys, "【当前】c1") {
		t.Fatalf("自愈后当前步骤应为 c1: %q", acc.redirAgent)
	}
	rec := dbop.QueryRow(s.db, `SELECT status FROM task_steps WHERE step_id=?`, pid)
	if rec.Int("status") != StepRunning {
		t.Fatalf("父步骤应保持聚合的执行中状态，实际 %d", rec.Int("status"))
	}
	// 无未执行叶子（子步骤全部已执行）时仍报错
	dbop.Exec(s.db, `UPDATE task_steps SET status=? WHERE parent_step=?`, StepSuccess, pid)
	m = execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_status":2,"prev_result":"完成"}`)
	if m["ok"] != false || !strings.Contains(fmt.Sprint(m["error"]), "没有执行中的步骤") {
		t.Fatalf("无未执行叶子应报错: %v", m)
	}
}

func TestProgressMessageStepResults(t *testing.T) {
	long := strings.Repeat("长", 600)
	steps := []Step{
		{StepID: "s1", Title: "成功步", Status: StepSuccess, Result: sql.NullString{String: long, Valid: true}},
		{StepID: "s2", Title: "空结果步", Status: StepSuccess},
		{StepID: "s3", Title: "待执行", Status: StepPending},
	}
	roots, byID := stepTree(steps)
	var b strings.Builder
	walkSteps(&b, roots, byID, byID["s3"])
	msg := b.String()
	if !strings.Contains(msg, "[成功] 成功步\n  - **执行结果**：") {
		t.Fatalf("缺成功步骤结果: %q", msg)
	}
	if strings.Contains(msg, long) { // 600 字应被截断到 500+省略号
		t.Fatalf("超长结果未截断")
	}
	// 载体消息极简：仅含 task_id，不含 git 状态
	msg = progressMessage("t1")
	if !strings.Contains(msg, "task_id: t1") || strings.Contains(msg, "## git 状态") {
		t.Fatalf("载体消息内容异常: %q", msg)
		t.Fatalf("载体消息内容异常: %q", msg)
	}
}

func TestTaskSystemPromptFull(t *testing.T) {
	s := newTestStore(t)
	id := newTaskFor(t, s)
	dbop.Exec(s.db, `UPDATE tasks SET constraints='只做分内事' WHERE task_id=?`, id)
	long2500 := strings.Repeat("上", 2500)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status, result) VALUES ('s1', ?, NULL, 1, '历史步', 'd', 2, ?)`, id, long2500)
	dbop.Exec(s.db, `INSERT INTO task_steps (step_id, task_id, parent_step, position,
		title, description, status) VALUES ('s2', ?, NULL, 2, '当前步', '做事情', 1)`, id)
	all := s.getSteps(id)
	roots, byID := stepTree(all)
	sys, _, err := s.taskSystemPromptFull(id, roots, byID, byID["s2"], []string{"/a/b.go"}, "s1")
	if err != nil {
		t.Fatal(err)
	}
	// 任务头：真实 status + auto_advance + title，紧随状态不可信声明
	if !strings.Contains(sys, "## 当前任务（status=planning，auto_advance=0）：测试任务") {
		t.Fatalf("缺任务头: %s", sys)
	}
	if !strings.Contains(sys, "任务状态以本行为准") || !strings.Contains(sys, "一律不可信") {
		t.Fatalf("缺状态不可信声明: %s", sys)
	}
	// 约束段标题写明与状态无关
	if !strings.Contains(sys, "### 约束（业务约束，与任务状态无关）") || !strings.Contains(sys, "只做分内事") {
		t.Fatalf("缺约束段: %s", sys)
	}
	// 当前步骤详情
	if !strings.Contains(sys, "step_id: s2") || !strings.Contains(sys, "做事情") {
		t.Fatalf("缺当前步骤详情: %s", sys)
	}
	// 上一步结果 2000 截断
	if !strings.Contains(sys, "### 上一步结果") || strings.Contains(sys, long2500) {
		t.Fatalf("上一步结果应截断到 2000 字")
	}
	// 步骤清单：历史结果 500 截断，当前步只显示标题
	if !strings.Contains(sys, "【当前】当前步") || !strings.Contains(sys, "[成功] 历史步") {
		t.Fatalf("步骤清单异常: %s", sys)
	}
	// 沉淀段落
	if !strings.Contains(sys, "### 涉及文件与命令（步骤间沉淀）\n- /a/b.go") {
		t.Fatalf("缺沉淀段落: %s", sys)
	}
	// cur==nil 但树上还有步骤：仍按收尾提示
	sys2, _, err := s.taskSystemPromptFull(id, roots, byID, nil, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sys2, "task_update(status=done)") {
		t.Fatalf("cur==nil 应提示收尾: %s", sys2)
	}
	// cur==nil 且树上没有任何步骤：提示先写计划，不得当作收尾（与 auto_advance 无关）
	for _, adv := range []int{0, 1} {
		dbop.Exec(s.db, `UPDATE tasks SET auto_advance=? WHERE task_id=?`, adv, id)
		sys3, _, err := s.taskSystemPromptFull(id, nil, nil, nil, nil, "")
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(sys3, "task_plan") || strings.Contains(sys3, "task_update(status=done)") {
			t.Fatalf("无步骤应提示先写计划（auto_advance=%d）: %s", adv, sys3)
		}
	}
}

func TestTaskNextStepPairValidation(t *testing.T) {
	s := newTestStore(t)
	acc := &fakeAccum{}
	ts := Tools(s, acc, nil)
	id := newTaskFor(t, s)
	// 计划阶段不参与重定向计数（计划写完本身会重定向，见 TestTaskNextStepRedirect）
	execTool(t, Tools(s, nil, nil), "task_plan", `{"task_id":"`+id+`","steps":[{"title":"s1","description":"d"}]}`)
	// 无参开工
	execTool(t, ts, "task_next_step", `{"task_id":"`+id+`"}`)
	// 只带 prev_result：应硬报错，不重定向
	m := execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_result":"r"}`)
	if m["ok"] != false || !strings.Contains(m["error"].(string), "成对") {
		t.Fatalf("缺 prev_status 应报错: %v", m)
	}
	if acc.redirCalls != 1 {
		t.Fatalf("报错时不应重定向: redirCalls=%d", acc.redirCalls)
	}
	// 只带 prev_status：应硬报错
	m = execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_status":2}`)
	if m["ok"] != false || !strings.Contains(m["error"].(string), "成对") {
		t.Fatalf("缺 prev_result 应报错: %v", m)
	}
	// 成对提供：正常推进并重定向
	m = execTool(t, ts, "task_next_step", `{"task_id":"`+id+`","prev_status":2,"prev_result":"完成"}`)
	if m["ok"] != true || acc.redirCalls != 2 {
		t.Fatalf("成对调用应正常推进: ok=%v redirCalls=%d", m["ok"], acc.redirCalls)
	}
}

// TestSinceSeconds 覆盖 since 时间窗口换算：正常 24h/7d/2w 与非法格式，
// 以及极大数不溢出（int64 计算 + 上限校验，超限报错而非回绕成负数）。
func TestSinceSeconds(t *testing.T) {
	okCases := []struct {
		in   string
		want int64
	}{
		{"24h", 24 * 3600},
		{"7d", 7 * 24 * 3600},
		{"2w", 2 * 7 * 24 * 3600},
	}
	for _, c := range okCases {
		got, err := sinceSeconds(c.in)
		if err != nil || got != c.want {
			t.Errorf("sinceSeconds(%q) = %d, %v; want %d, nil", c.in, got, err, c.want)
		}
	}
	badCases := []string{
		"", "abc", "0h", "-1d", "7", "7x",
		// 极大数：乘法不得溢出回绕，须报超限错。
		"9223372036854775807w",
	}
	for _, in := range badCases {
		if got, err := sinceSeconds(in); err == nil {
			t.Errorf("sinceSeconds(%q) 应报错，实际返回 %d", in, got)
		}
	}
}
