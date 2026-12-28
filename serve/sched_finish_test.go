package serve

import (
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// schedTestFinishExec 造一条「本轮已跑完」的执行记录：插 pending exec + 预创建 planning
// 任务，再把任务置终态（schedFinishExec 只认 task 是否终态）。返回 exec 结构与 task_id。
func schedTestFinishExec(t *testing.T, def schedDef, at time.Time) (schedExec, string) {
	t.Helper()
	execID, taskID := schedTestPendingExec(t, def, at)
	if err := tasksStore.SetStatus(taskID, task.StatusDone, "测试收尾"); err != nil {
		t.Fatalf("置任务终态失败: %v", err)
	}
	ex := schedExec{ID: execID, ScheduleID: def.ID, ScheduledAt: at.Unix(), Status: "running"}
	ex.TaskID.Valid, ex.TaskID.String = true, taskID
	// 模拟 schedClaimExec 已认领：库里置 running，避免 schedHasExecStatus(pending) 误判
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, execID)
	return ex, taskID
}

// schedTestPendingAt 取该定义名下唯一一条 pending 的计划时刻。
func schedTestPendingAt(t *testing.T, schedID string) time.Time {
	t.Helper()
	var sec int64
	dbop.FetchRow(dbop.Query(cf.DB(),
		`SELECT scheduled_at FROM schedule_exec WHERE schedule_id=? AND status='pending'`, schedID),
		func(r dbop.Record) bool { sec = r.Int("scheduled_at"); return true })
	if sec == 0 {
		t.Fatalf("定义 %s 没有 pending 记录", schedID)
	}
	return time.Unix(sec, 0)
}

// TestSchedFinishExecNoReschedule 收尾只回写终态，不排下一条——下一条由认领时的
// schedPrefetchNext 预生成，收尾不再负责排期。
func TestSchedFinishExecNoReschedule(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-fin-daily", "每日闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")

	prev := time.Now().UTC().Add(-3 * time.Hour)
	ex, taskID := schedTestFinishExec(t, def, prev)
	schedFinishExec(ex, def, taskID, "")

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("收尾不应排下一条 pending，实际 %d 条", n)
	}
	if n := schedTestExecsOf(t, def.ID, "done"); n != 1 {
		t.Errorf("收尾应把执行记录置 done，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
		t.Errorf("周期定义收尾不应停用，enabled=%d", en)
	}
}

// TestSchedPrefetchNextPhaseAnchorDaily 预生成相位锚定：下一条由「本次 scheduled_at」
// 推进，时刻点不因执行耗时漂移（daily 09:00 永远是本地 09:00）。
func TestSchedPrefetchNextPhaseAnchorDaily(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre-daily", "每日闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")
	def, _ = schedLoadDef(def.ID) // 规则文本写库后重读，内存 def 才带规则

	prev := time.Now().UTC().Add(-3 * time.Hour)
	ex, _ := schedTestFinishExec(t, def, prev)
	schedPrefetchNext(ex, def)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("预生成后应恰有一条 pending，实际 %d 条", n)
	}
	next := schedTestPendingAt(t, def.ID)
	if !next.After(time.Now().UTC()) {
		t.Errorf("下一条必须晚于当前时刻，实际 %s", next)
	}
	al := next.In(time.Local)
	if al.Hour() != 9 || al.Minute() != 0 {
		t.Errorf("相位应保持本地 09:00，实际 %s", al.Format("2006-01-02 15:04"))
	}
	// 预创建 planning 任务并回写 task_id
	var taskID string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
	if taskID == "" {
		t.Error("预生成的 pending 应预创建 planning 任务并回写 task_id")
	} else if st, _, _ := tasksStore.StatusOf(taskID); st != task.StatusPlanning {
		t.Errorf("预创建任务应为 planning，实际 %s", st)
	}
}

// TestSchedPrefetchNextPhaseAnchorHourly hourly 以「上一次计划时刻 + N 小时」为相位。
func TestSchedPrefetchNextPhaseAnchorHourly(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre-hourly", "小时闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "2", "")
	def, _ = schedLoadDef(def.ID)

	prev := time.Now().UTC().Add(-30 * time.Minute)
	ex, _ := schedTestFinishExec(t, def, prev)
	schedPrefetchNext(ex, def)

	next := schedTestPendingAt(t, def.ID)
	want := prev.Add(2 * time.Hour)
	if next.Sub(want).Abs() > time.Second {
		t.Errorf("下一条应为 上一次计划时刻+2h=%s，实际 %s", want, next)
	}
}

// TestSchedPrefetchNextPhaseFallback 相位推进到的时刻已过去（执行耗时跨过周期）时，
// 退化为从 now 重算一次，保证排出的下一条一定在未来。
func TestSchedPrefetchNextPhaseFallback(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre-fallback", "跨周期闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "1", "")
	def, _ = schedLoadDef(def.ID)

	prev := time.Now().UTC().Add(-5 * time.Hour) // prev+1h 早已过去
	ex, _ := schedTestFinishExec(t, def, prev)
	schedPrefetchNext(ex, def)

	next := schedTestPendingAt(t, def.ID)
	now := time.Now().UTC()
	if !next.After(now) {
		t.Fatalf("下一条必须晚于当前时刻，实际 %s（now=%s）", next, now)
	}
	if d := next.Sub(now); d > time.Hour+time.Minute {
		t.Errorf("应退化为 now+1h，实际相差 %s", d)
	}
}

// TestSchedPrefetchNextKeepsExistingPending 已有一条 pending（如执行期间用户编辑定义时
// 重排）时不重复插入，保持「每个定义至多一条 pending」。
func TestSchedPrefetchNextKeepsExistingPending(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre-dup", "重复排期闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")
	def, _ = schedLoadDef(def.ID)

	prev := time.Now().UTC().Add(-3 * time.Hour)
	ex, _ := schedTestFinishExec(t, def, prev)
	keepAt := time.Now().UTC().Add(48 * time.Hour)
	schedTestPendingExec(t, def, keepAt)

	schedPrefetchNext(ex, def)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("已有 pending 时不应重复插入，实际 %d 条", n)
	}
	if got := schedTestPendingAt(t, def.ID); got.Sub(keepAt).Abs() > time.Second {
		t.Errorf("应保留既有那条 pending（%s），实际 %s", keepAt, got)
	}
}

// TestSchedPrefetchNextOnce once 不预生成下一条。
func TestSchedPrefetchNextOnce(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(-time.Hour).Unix()
	def := schedTestDefRow(t, uid, "sched-pre-once", "一次性闹钟", "提醒", schedRepeatOnce, &onceAt)

	ex, _ := schedTestFinishExec(t, def, time.Now().UTC().Add(-time.Hour))
	schedPrefetchNext(ex, def)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("once 不应预生成 pending，实际 %d 条", n)
	}
}

// TestSchedPrefetchNextInvalidRule 规则非法时告警且不插永不触发的 pending，定义保持启用。
func TestSchedPrefetchNextInvalidRule(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre-bad", "坏规则闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "25:00") // 非法时间点
	def, _ = schedLoadDef(def.ID)

	ex, _ := schedTestFinishExec(t, def, time.Now().UTC().Add(-time.Hour))
	schedPrefetchNext(ex, def)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("规则非法时不应插 pending，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
		t.Errorf("规则非法不应停用定义，enabled=%d", en)
	}
}

// TestSchedFinishExecOnceUnchanged once 语义不变：收尾即 enabled=0，不排下一条。
func TestSchedFinishExecOnceUnchanged(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(-time.Hour).Unix()
	def := schedTestDefRow(t, uid, "sched-fin-once", "一次性闹钟", "提醒", schedRepeatOnce, &onceAt)

	ex, taskID := schedTestFinishExec(t, def, time.Now().UTC().Add(-time.Hour))
	schedFinishExec(ex, def, taskID, "")

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("once 收尾后不应再排 pending，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 0 {
		t.Errorf("once 收尾后应停用，enabled=%d", en)
	}
}

// TestSchedOnSavedRunImmediately 保存时勾选立即执行（hourly）：一个事务内直插
// status='running' 的 now 记录（无 pending→claim 中间态），随后预生成下一条 pending
// （相位锚 = now）并回写 task_id；后台执行经 schedStartRun 注入点起跑。
func TestSchedOnSavedRunImmediately(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-run-now", "立即执行闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "2", "")
	def, _ = schedLoadDef(def.ID) // 规则文本写库后重读，内存 def 才带 repeat_every

	started := make(chan schedExec, 1)
	stubSchedStartRun(t, func(ex schedExec, _ schedDef) { started <- ex })
	schedOnSaved(def, true)

	if n := schedTestExecsOf(t, def.ID, "running"); n != 1 {
		t.Fatalf("勾选立即执行后应恰有一条 running，实际 %d 条", n)
	}
	var runAt int64
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT scheduled_at FROM schedule_exec WHERE schedule_id=? AND status='running'`, def.ID),
		func(r dbop.Record) bool { runAt = r.Int("scheduled_at"); return true })
	runTime := time.Unix(runAt, 0)
	if d := time.Since(runTime).Abs(); d > time.Minute {
		t.Errorf("running 记录应直插为 now，偏差 %s 过大", d)
	}
	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("立即路径应预生成恰一条 pending，实际 %d 条", n)
	}
	next := schedTestPendingAt(t, def.ID)
	now := time.Now().UTC()
	if d := next.Sub(now); d <= 0 || d > 2*time.Hour+time.Minute {
		t.Errorf("下一条应约为 now+2h，实际 %s（now=%s）", next, now)
	}
	var taskID string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
	if taskID == "" {
		t.Error("预生成的 pending 应预创建 planning 任务并回写 task_id")
	}
	select {
	case ex := <-started:
		if ex.ScheduleID != def.ID {
			t.Errorf("schedStartRun 应以本定义起跑，实际 schedule=%s", ex.ScheduleID)
		}
	default:
		t.Error("立即路径应经 schedStartRun 起后台执行")
	}
}

// TestSchedOnSavedNoRunImmediately 不勾选立即执行：照旧排一条未来 pending，无 running。
func TestSchedOnSavedNoRunImmediately(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-no-run-now", "普通保存闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "2", "")
	def, _ = schedLoadDef(def.ID)

	schedOnSaved(def, false)

	if n := schedTestExecsOf(t, def.ID, "running"); n != 0 {
		t.Errorf("未勾选立即执行不应有 running，实际 %d 条", n)
	}
	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("未勾选时应照旧排一条 pending，实际 %d 条", n)
	}
	if next := schedTestPendingAt(t, def.ID); !next.After(time.Now().UTC()) {
		t.Errorf("首条 pending 应在未来，实际 %s", next)
	}
}

// TestSchedOnSavedRuleChangeDuringExec 执行期间改规则：保存联动层重排——旧 pending
// 与旧预创建任务被清掉，新 pending 按改后的规则 B 从当前时刻重算。
func TestSchedOnSavedRuleChangeDuringExec(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-rule-change", "改规则闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "2", "")
	def, _ = schedLoadDef(def.ID)
	stubSchedStartRun(t, func(schedExec, schedDef) {})

	// 规则 A：every=2h，保存排首条 pending
	schedOnSaved(def, false)
	oldTask := dbop.QueryRow(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID).Str("task_id")
	if oldTask == "" {
		t.Fatal("规则 A 保存后应有 pending 且已立项")
	}

	// 改规则 B：every=5h，再次保存（模拟执行期间用户编辑定义）
	schedTestSetRule(t, def.ID, "5", "")
	def, _ = schedLoadDef(def.ID)
	schedOnSaved(def, false)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("改规则后应恰有一条 pending，实际 %d 条", n)
	}
	next := schedTestPendingAt(t, def.ID)
	now := time.Now().UTC()
	if d := next.Sub(now); d <= 0 || d > 5*time.Hour+time.Minute {
		t.Errorf("新 pending 应按规则 B 约为 now+5h，实际 %s（now=%s）", next, now)
	}
	if _, _, err := tasksStore.StatusOf(oldTask); err == nil {
		t.Error("旧 pending 的预创建任务应被物理删除")
	}
	newTask := dbop.QueryRow(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID).Str("task_id")
	if newTask == "" || newTask == oldTask {
		t.Fatalf("改规则后应重新立项新任务: new=%q old=%q", newTask, oldTask)
	}
}

// TestSchedOnSavedRunImmediatelyHourlyOnly run_immediately 仅 hourly 生效：
// 其它规则勾选了也只落普通排期（无 running、恰一条按所选规则算出的 pending，
// once 保留用户指定时刻），定义保持启用。
func TestSchedOnSavedRunImmediatelyHourlyOnly(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	stubSchedStartRun(t, func(schedExec, schedDef) {})
	onceAt := time.Now().UTC().Add(2 * time.Hour).Unix()
	cases := []struct {
		id     string
		repeat string
		every  string
		tod    string
		onceAt int64
	}{
		{"sched-ri-hourly", schedRepeatHourly, "2", "", 0},
		{"sched-ri-daily", schedRepeatDaily, "", "09:00", 0},
		{"sched-ri-weekly", schedRepeatWeekly, "1", "09:00", 0},
		{"sched-ri-monthly", schedRepeatMonthly, "1", "09:00", 0},
		{"sched-ri-once", schedRepeatOnce, "", "", onceAt},
	}
	for _, c := range cases {
		at := c.onceAt
		var atPtr *int64
		if at != 0 {
			atPtr = &at
		}
		def := schedTestDefRow(t, uid, c.id, "立即执行"+c.repeat, "巡检", c.repeat, atPtr)
		schedTestSetRule(t, def.ID, c.every, c.tod)
		def, _ = schedLoadDef(def.ID)

		schedOnSaved(def, true)

		wantRunning := 0
		if c.repeat == schedRepeatHourly {
			wantRunning = 1
		}
		if n := schedTestExecsOf(t, def.ID, "running"); n != wantRunning {
			t.Errorf("%s: running 应为 %d，实际 %d", c.repeat, wantRunning, n)
		}
		if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
			t.Errorf("%s: 应恰有一条 pending，实际 %d 条", c.repeat, n)
		}
		if c.repeat == schedRepeatOnce {
			got := schedTestPendingAt(t, def.ID)
			want := time.Unix(c.onceAt, 0)
			if got.Sub(want).Abs() > time.Second {
				t.Errorf("once 应保留用户指定时刻 %s，实际 %s", want, got)
			}
		}
		if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
			t.Errorf("%s: 勾选立即执行不应停用定义，enabled=%d", c.repeat, en)
		}
	}
}
