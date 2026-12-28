package serve

import (
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// stubSchedRunTurn 替换执行回合实现，测试结束自动还原（避免真调 LLM）。
func stubSchedRunTurn(t *testing.T, fn func(uid uint64, sid, content, vendor, model string, sel chatParam)) {
	t.Helper()
	prev := schedRunTurn
	schedRunTurn = fn
	t.Cleanup(func() { schedRunTurn = prev })
}

// stubSchedStartRun 替换后台执行入口（schedStartRun 注入点），测试结束自动还原：
// 既拦截真实回合的起跑，也让用例能断言「执行入口被调用」。
func stubSchedStartRun(t *testing.T, fn func(ex schedExec, def schedDef)) {
	t.Helper()
	prev := schedStartRun
	schedStartRun = fn
	t.Cleanup(func() { schedStartRun = prev })
}

// schedTestDefRow 写入一条完整定义行（含归属用户与 once_at，unix 秒），返回定义。
func schedTestDefRow(t *testing.T, uid uint64, id, name, prompt, repeat string, onceAt *int64) schedDef {
	t.Helper()
	// 种一个全局可用模型（幂等），供 schedPickModel 按 model_id 解析
	dbop.Exec(cf.DB(), `INSERT INTO vendors (name, base_url, api_key, charge_by)
		SELECT 'vendor-x', 'https://x.example', 'k', 'token'
		WHERE NOT EXISTS (SELECT 1 FROM vendors WHERE name='vendor-x')`)
	dbop.Exec(cf.DB(), `INSERT INTO models (vendor_id, name)
		SELECT v.id, 'model-x' FROM vendors v
		WHERE v.name='vendor-x' AND NOT EXISTS
		  (SELECT 1 FROM models m JOIN vendors v2 ON v2.id=m.vendor_id WHERE v2.name='vendor-x' AND m.name='model-x')`)
	mid := dbop.QueryRow(cf.DB(), `SELECT m.id FROM models m JOIN vendors v ON v.id=m.vendor_id
		WHERE v.name='vendor-x' AND m.name='model-x'`).Int("id")
	var oa sql.NullInt64
	if onceAt != nil {
		oa = sql.NullInt64{Int64: *onceAt, Valid: true}
	}
	dbop.Exec(cf.DB(), `INSERT INTO scheduled_tasks
		(id,user_id,enabled,name,prompt,model_id,model_params,timeout_minutes,repeat_type,once_at)
		VALUES (?,?,1,?,?,?,?,5,?,?)`,
		id, strconv.FormatUint(uid, 10), name, prompt, mid, "", repeat, oa)
	return schedDef{
		ID: id, UserID: strconv.FormatUint(uid, 10), Name: name, Prompt: prompt,
		ModelID: mid, TimeoutMinutes: 5, RepeatType: repeat, OnceAt: oa,
	}
}

// schedTestTaskStatus 读回 task 状态与结果色。
func schedTestTaskStatus(t *testing.T, taskID string) (string, string) {
	t.Helper()
	status, class, err := tasksStore.StatusOf(taskID)
	if err != nil {
		t.Fatalf("读 task 状态失败: %v", err)
	}
	return status, class
}

// nextPlannedAt 的表驱动单测见 sched_nextplanned_test.go（覆盖四种周期类型与非法规则）。

// TestSchedOverlayAndPrompt 默认约束模板与首轮提示词必须含无人值守约束的关键表述。
func TestSchedOverlayAndPrompt(t *testing.T) {
	const taskID = "task-overlay"
	ov := schedOverlay()
	for _, want := range []string{"禁止提问", "必须推进到终态", "send_notification", "task_plan", "task_new"} {
		if !strings.Contains(ov, want) {
			t.Fatalf("默认约束模板缺少 %q：\n%s", want, ov)
		}
	}
	p := schedFirstPrompt(schedDef{Name: "闹钟", Prompt: "检查服务是否存活"}, taskID)
	if p != "执行"+taskID+"，不需要别的解释。" {
		t.Fatalf("首轮提示词应为极简形态：\n%s", p)
	}
}

// TestSchedSelPatch model_params 是 paramsPatch 同名 JSON；空串/非法 JSON 不产生补丁。
func TestSchedSelPatch(t *testing.T) {
	var defaults chatParam
	defaults.Load(cf.DB())
	base := resolveChatParams(defaults, chatParam{}, nil)
	if got := resolveChatParams(defaults, chatParam{}, schedSelPatch("")); got != base {
		t.Fatalf("空 model_params 应完全跟随默认：%+v vs %+v", got, base)
	}
	if schedSelPatch("not-json") != nil {
		t.Fatal("非法 JSON 应返回 nil 补丁")
	}
	spec := schedSelPatch(`{"temperature":0.9,"reasoning":"high","max_rounds":12}`)
	if spec == nil {
		t.Fatal("合法 JSON 应产出补丁")
	}
	sel := resolveChatParams(defaults, chatParam{}, spec)
	if sel.Temperature != 0.9 || sel.Reasoning != "high" || sel.MaxRounds != 12 {
		t.Fatalf("参数补丁未生效：%+v", sel)
	}
}

// TestSchedEnsureTask 触发即立项：无预建占位时现建一条全新 task（标题含定义名），
// description/constraints 取定义（constraints 为代码常量，创建时一次写入）、状态 planning→running、
// 步骤仍为空；执行记录已记下 task_id 时视为同一次执行的自愈续跑，直接沿用不重复立项。
func TestSchedEnsureTask(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-task", "闹钟", "检查服务", "once", nil)

	got, err := schedEnsureTask(schedExec{ID: 7, ScheduleID: def.ID}, def)
	if err != nil {
		t.Fatalf("schedEnsureTask 失败: %v", err)
	}
	d, steps, _, err := tasksStore.Detail(got)
	if err != nil {
		t.Fatalf("读任务详情失败: %v", err)
	}
	if d.Status != task.StatusRunning {
		t.Fatalf("推入执行后状态应为 running，实际 %s", d.Status)
	}
	if d.Title != def.Name {
		t.Fatalf("标题应以定义名为主体：%q", d.Title)
	}
	if !strings.Contains(d.Description, "检查服务") {
		t.Fatalf("description 应保留原始需求：%q", d.Description)
	}
	if d.Constraints != schedDefaultConstraints {
		t.Fatalf("constraints 应取代码常量 schedDefaultConstraints：%q", d.Constraints)
	}
	if len(steps) != 0 {
		t.Fatalf("系统不预规划，步骤应为空，实际 %d 条", len(steps))
	}

	// 同一次执行的自愈续跑：exec 已记下 task_id 就沿用，不新建。
	ex := schedExec{ID: 7, ScheduleID: def.ID, TaskID: sql.NullString{String: got, Valid: true}}
	again, err := schedEnsureTask(ex, def)
	if err != nil || again != got {
		t.Fatalf("同一次执行应沿用已记下的 task：%q %v", again, err)
	}
}

// TestSchedEnsureSession 执行会话按闹钟名建档、origin='scheduled'，且第二次复用同一会话。
func TestSchedEnsureSession(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-sess", "每晚巡检", "巡检", "daily", nil)
	uid2, sid, err := schedEnsureSession(schedExec{ID: 8, ScheduleID: def.ID}, def)
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	if uid2 != uid || sid == "" {
		t.Fatalf("返回 uid/sid 异常: %d %q", uid2, sid)
	}
	if origin := sessionOrigin(sid); origin != sessionOriginScheduled {
		t.Fatalf("执行会话 origin 应为 %q，实际 %q", sessionOriginScheduled, origin)
	}
	title := dbop.QueryRow(cf.DB(), `SELECT title FROM sessions WHERE id=?`, sid).Str("title")
	if title != def.Name {
		t.Fatalf("会话标题应直接取闹钟名 %q，实际 %q", def.Name, title)
	}
	ex := schedExec{ID: 8, ScheduleID: def.ID, SessionID: sql.NullString{String: sid, Valid: true}}
	if _, again, err := schedEnsureSession(ex, def); err != nil || again != sid {
		t.Fatalf("已记下会话时应复用：sid=%q err=%v", again, err)
	}
}

// TestSchedRunOnce 一次 once 全链路：执行回合把 task 推到 done 后，exec 置 done、
// 记下 task_id/session_id、once 定义 enabled=0，且不预生成下一条 pending。
func TestSchedRunOnce(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-once", "一次性巡检", "检查服务", "once", nil)
	taskID, err := tasksStore.CreateScheduledTask(def.ID, def.Name, "等待调度", "")
	if err != nil {
		t.Fatalf("建占位任务失败: %v", err)
	}
	execID := schedTestExec(t, def.ID, time.Now().Unix())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET task_id=?, status='running' WHERE id=?`, taskID, execID)

	var gotContent, gotSID string
	stubSchedRunTurn(t, func(_ uint64, sid, content, _, _ string, _ chatParam) {
		gotSID, gotContent = sid, content
		if err := tasksStore.SetStatus(taskID, task.StatusDone, ""); err != nil {
			t.Fatalf("置终态失败: %v", err)
		}
	})

	ex, err := schedLoadExec(execID)
	if err != nil {
		t.Fatalf("读执行记录失败: %v", err)
	}
	schedRun(ex, def)

	if gotSID == "" || !strings.Contains(gotContent, taskID) {
		t.Fatalf("执行回合未按预期启动：sid=%q content=%q", gotSID, gotContent)
	}
	if status, _ := schedTestTaskStatus(t, taskID); status != task.StatusDone {
		t.Fatalf("task 应为 done，实际 %s", status)
	}
	fin := dbop.QueryRow(cf.DB(), `SELECT status,task_id,session_id FROM schedule_exec WHERE id=?`, execID)
	if fin.Str("status") != "done" {
		t.Fatalf("exec 应置 done，实际 %q", fin.Str("status"))
	}
	if fin.Str("task_id") != taskID || fin.Str("session_id") != gotSID {
		t.Fatalf("exec 未记下 task_id/session_id：%q %q", fin.Str("task_id"), fin.Str("session_id"))
	}
	if enabled := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); enabled != 0 {
		t.Fatalf("once 跑完定义应置 enabled=0，实际 %d", enabled)
	}
	if n := len(dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID))); n != 0 {
		t.Fatalf("once 不应预生成下一条 pending，实际 %d 条", n)
	}
}

// TestSchedRunUnfinished 回合结束但 task 未终态：exec 留 running 等自愈，定义保持 enabled。
func TestSchedRunUnfinished(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-unfinished", "巡检", "检查服务", "daily", nil)
	taskID, _ := tasksStore.CreateScheduledTask(def.ID, def.Name, "等待调度", "")
	execID := schedTestExec(t, def.ID, time.Now().Unix())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET task_id=?, status='running' WHERE id=?`, taskID, execID)
	stubSchedRunTurn(t, func(_ uint64, _, _, _, _ string, _ chatParam) {})

	ex, err := schedLoadExec(execID)
	if err != nil {
		t.Fatalf("读执行记录失败: %v", err)
	}
	schedRun(ex, def)

	if got := schedExecStatus(t, execID); got != "running" {
		t.Fatalf("未终态时 exec 应留 running（不判失败），实际 %q", got)
	}
	enabled := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled")
	if enabled != 1 {
		t.Fatalf("未跑完不应停用定义，实际 enabled=%d", enabled)
	}
}

// TestSchedEnsureTaskWritesDefaultConstraints 推入任务后 constraints 取代码常量默认模板。
func TestSchedEnsureTaskWritesDefaultConstraints(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-ov", "巡检", "检查服务", "once", nil)
	execID := schedTestExec(t, def.ID, time.Now().Unix())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, execID)
	_, sid, err := schedEnsureSession(schedExec{ID: execID, ScheduleID: def.ID}, def)
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	taskID, err := schedEnsureTask(schedExec{ID: execID, ScheduleID: def.ID}, def)
	if err != nil {
		t.Fatalf("推入任务失败: %v", err)
	}
	schedMarkExec(execID, taskID, sid)
	rec := dbop.QueryRow(tasksStore.DB(), `SELECT description, constraints FROM tasks WHERE task_id=?`, taskID)
	if rec["description"] == nil {
		t.Fatal("任务不存在")
	}
	if got := rec.Str("description"); got != "检查服务" {
		t.Fatalf("description 应为纯需求原文，实际 %q", got)
	}
	if got := rec.Str("constraints"); got != schedDefaultConstraints {
		t.Fatalf("constraints 应为默认模板，实际 %q", got)
	}
}

// TestSchedSessionHiddenFromSidebar 侧栏列表只列用户会话：origin='scheduled' 的执行会话不出现。
func TestSchedSessionHiddenFromSidebar(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	schedSID, err := schedNewSession(uid, "每晚巡检")
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	userSID, err := updateSession(uid, "", "我的会话")
	if err != nil {
		t.Fatalf("建用户会话失败: %v", err)
	}
	// 建新会话触发的空会话 GC 不得清掉执行会话
	for _, sid := range gcEmptySessions(uid, userSID) {
		if sid == schedSID {
			t.Fatalf("执行会话不应被空会话 GC 删除")
		}
	}
	if rec := dbop.QueryRow(cf.DB(), `SELECT id FROM sessions WHERE id=?`, schedSID); rec["id"] == nil {
		t.Fatal("执行会话被 GC 删除后不应消失")
	}

	req := httptest.NewRequest("GET", "/api/sessions", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int `json:"code"`
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if env.Code != 0 && env.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", env.Code, rr.Body.String())
	}
	ids := map[string]bool{}
	for _, s := range env.Data {
		ids[s.ID] = true
	}
	if !ids[userSID] {
		t.Fatalf("用户会话应在侧栏列表中：%v", ids)
	}
	if ids[schedSID] {
		t.Fatalf("执行会话不应出现在侧栏：%v", ids)
	}
}

// TestSchedSessionMetaEndpoint 执行会话虽不在侧栏，但单会话元信息接口必须能取到它：
// task 详情页据此切入查看（查看入口收敛在 task 详情页）。
func TestSchedSessionMetaEndpoint(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	sid, err := schedNewSession(uid, "每晚巡检")
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}

	req := httptest.NewRequest("GET", "/api/sessions/"+sid+"/meta", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if env.Code != 0 && env.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", env.Code, rr.Body.String())
	}
	if got := env.Data["title"]; got != "每晚巡检" {
		t.Fatalf("标题应为闹钟名，实际 %v", got)
	}
	if got := env.Data["streaming"]; got != "0" {
		t.Fatalf("无进行中的回合应 streaming=0，实际 %v", got)
	}
}

// TestTaskDetailSchedExecEntry 定时任务生成的 task 详情要回带关联执行记录（含执行会话 ID），
// 普通任务的 sched_exec 必须为 null（前端据此不渲染定时任务区）。
func TestTaskDetailSchedExecEntry(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	sid, err := schedNewSession(uid, "每晚巡检")
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	const schedID = "sched-detail"
	taskID, err := tasksStore.CreateScheduledTask(schedID, "巡检任务", "检查服务是否存活", "")
	if err != nil {
		t.Fatalf("建定时任务失败: %v", err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id,scheduled_at,status,task_id,session_id)
		VALUES (?,?,?,?,?)`, schedID, time.Now().Unix(), "done", taskID, sid)

	detail := func(id string) struct {
		Code int `json:"code"`
		Data struct {
			Task struct {
				SchedID string `json:"sched_id"`
			} `json:"task"`
			SchedExec *schedExecInfo `json:"sched_exec"`
		} `json:"data"`
	} {
		t.Helper()
		req := httptest.NewRequest("GET", "/api/tasks/"+id, nil)
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		var env struct {
			Code int `json:"code"`
			Data struct {
				Task struct {
					SchedID string `json:"sched_id"`
				} `json:"task"`
				SchedExec *schedExecInfo `json:"sched_exec"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v body=%s", err, rr.Body.String())
		}
		if env.Code != 0 && env.Code != http.StatusOK {
			t.Fatalf("code=%d body=%s", env.Code, rr.Body.String())
		}
		return env
	}

	got := detail(taskID)
	if got.Data.Task.SchedID != schedID {
		t.Fatalf("详情应回带 sched_id=%q，实际 %q", schedID, got.Data.Task.SchedID)
	}
	if got.Data.SchedExec == nil {
		t.Fatal("定时任务详情应回带 sched_exec")
	}
	if got.Data.SchedExec.SessionID != sid || got.Data.SchedExec.Status != "done" {
		t.Fatalf("执行记录不对: %+v", *got.Data.SchedExec)
	}

	normalID, err := tasksStore.CreateTask(t.TempDir(), "普通任务", "描述", "", true, false)
	if err != nil {
		t.Fatalf("建普通任务失败: %v", err)
	}
	if plain := detail(normalID); plain.Data.SchedExec != nil {
		t.Fatalf("普通任务不应有 sched_exec：%+v", *plain.Data.SchedExec)
	}
}
