package serve

import (
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// TestSchedMissed 错过判定的边界：宽限窗口内不算错过，超过才算（纯函数，不依赖真实时间）。
func TestSchedMissed(t *testing.T) {
	now := time.Date(2026, 3, 2, 12, 0, 0, 0, time.UTC)
	cases := []struct {
		name string
		at   time.Time
		want bool
	}{
		{"未到期", now.Add(time.Minute), false},
		{"恰好到期", now, false},
		{"抖动 30s", now.Add(-30 * time.Second), false},
		{"抖动 59s", now.Add(-59 * time.Second), false},
		{"恰好等于宽限", now.Add(-schedMissedGrace), false},
		{"超过宽限 1s", now.Add(-schedMissedGrace - time.Second), true},
		{"超过宽限 61s", now.Add(-61 * time.Second), true},
		{"错过 1 小时", now.Add(-time.Hour), true},
	}
	for _, c := range cases {
		if got := schedMissed(c.at, now); got != c.want {
			t.Errorf("%s: schedMissed(%s, %s) = %v, 期望 %v", c.name, c.at, now, got, c.want)
		}
	}
}

// schedTestExecExists 判断 exec 行是否还在。
func schedTestExecExists(t *testing.T, execID int64) bool {
	t.Helper()
	n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM schedule_exec WHERE id=?`, execID).Int("c")
	return n > 0
}

// TestSchedDropMissedRecurring 周期定义错过：exec 行删除，预创建 planning 任务
// 置 done + 红结果色并发出 sched-red 通知（不静默丢弃）；定义本身保持启用
// （下一条由排期补上）。
func TestSchedDropMissedRecurring(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-miss-daily", "错过闹钟", "巡检", schedRepeatDaily, nil)
	at := time.Now().UTC().Add(-time.Hour)
	execID, taskID := schedTestPendingExec(t, def, at)

	ex := schedExec{ID: execID, ScheduleID: def.ID, ScheduledAt: at.Unix(), Status: "pending"}
	ex.TaskID.Valid, ex.TaskID.String = true, taskID
	schedDropMissed(ex, def)

	if schedTestExecExists(t, execID) {
		t.Error("错过的 pending exec 应被删除")
	}
	if st, class, err := tasksStore.StatusOf(taskID); err != nil {
		t.Fatalf("占位任务应保留: %v", err)
	} else {
		if st != task.StatusDone {
			t.Errorf("占位任务应置 done，实际 %s", st)
		}
		if class != task.ResultClassRed {
			t.Errorf("结果色应为 %s，实际 %s", task.ResultClassRed, class)
		}
	}
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM notifications WHERE class=?`, task.ResultClassRed).Int("c"); n == 0 {
		t.Error("周期定义错过必须留下 sched-red 通知，禁止静默丢弃")
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
		t.Errorf("周期定义错过不应停用，enabled=%d", en)
	}
}

// TestSchedDropMissedOnce 一次性定义错过：不静默丢任务——占位 task 置 done + 红结果色，
// 发出一条 sched-red 通知，定义置 enabled=0，exec 行删除。
func TestSchedDropMissedOnce(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(-time.Hour).Unix()
	def := schedTestDefRow(t, uid, "sched-miss-once", "一次性闹钟", "提醒", schedRepeatOnce, &onceAt)
	at := time.Now().UTC().Add(-time.Hour)
	execID, taskID := schedTestPendingExec(t, def, at)

	ex := schedExec{ID: execID, ScheduleID: def.ID, ScheduledAt: at.Unix(), Status: "pending"}
	ex.TaskID.Valid, ex.TaskID.String = true, taskID
	schedDropMissed(ex, def)

	if schedTestExecExists(t, execID) {
		t.Error("错过的 pending exec 应被删除")
	}
	st, class, err := tasksStore.StatusOf(taskID)
	if err != nil {
		t.Fatalf("占位任务应保留: %v", err)
	}
	if st != task.StatusDone {
		t.Errorf("占位任务应置 done，实际 %s", st)
	}
	if class != task.ResultClassRed {
		t.Errorf("结果色应为 %s，实际 %s", task.ResultClassRed, class)
	}
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM notifications WHERE class=?`, task.ResultClassRed).Int("c"); n == 0 {
		t.Error("一次性定义错过必须留下 sched-red 通知，禁止静默丢弃")
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 0 {
		t.Errorf("错过的一次性定义应停用，enabled=%d", en)
	}
}

// TestSchedFireDueDropsMissed 到期扫描接入：过期的 pending 不被执行，直接按错过丢弃。
func TestSchedFireDueDropsMissed(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	stubSchedStartRun(t, func(schedExec, schedDef) {})
	def := schedTestDefRow(t, uid, "sched-miss-fire", "过期闹钟", "巡检", schedRepeatDaily, nil)
	at := time.Now().UTC().Add(-time.Hour)
	execID, taskID := schedTestPendingExec(t, def, at)

	schedFireDue()

	if schedTestExecExists(t, execID) {
		t.Error("过期的 pending 应在扫描中被判错过并删除")
	}
	if st, _, err := tasksStore.StatusOf(taskID); err == nil && st == task.StatusRunning {
		t.Error("过期的 pending 不应被执行")
	}
}

// TestSchedFireDueDropsMissedOnce 到期扫描接入（一次性定义）：过期的一次性提醒不补跑，
// 但绝不静默丢弃——占位 task 置 done + sched-red 结果色 + 一条 sched-red 通知，
// 定义置 enabled=0，exec 行删除。
func TestSchedFireDueDropsMissedOnce(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	stubSchedStartRun(t, func(schedExec, schedDef) {})
	onceAt := time.Now().UTC().Add(-time.Hour).Unix()
	def := schedTestDefRow(t, uid, "sched-miss-fire-once", "过期一次性闹钟", "提醒", schedRepeatOnce, &onceAt)
	at := time.Now().UTC().Add(-time.Hour)
	execID, taskID := schedTestPendingExec(t, def, at)

	schedFireDue()

	if schedTestExecExists(t, execID) {
		t.Error("过期的一次性 pending 应在扫描中被判错过并删除")
	}
	st, class, err := tasksStore.StatusOf(taskID)
	if err != nil {
		t.Fatalf("占位任务应保留: %v", err)
	}
	if st != task.StatusDone {
		t.Errorf("占位任务应置 done，实际 %s", st)
	}
	if class != task.ResultClassRed {
		t.Errorf("结果色应为 %s，实际 %s", task.ResultClassRed, class)
	}
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM notifications WHERE class=?`, task.ResultClassRed).Int("c"); n == 0 {
		t.Error("过期的一次性定义必须留下 sched-red 通知，禁止静默丢弃")
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 0 {
		t.Errorf("过期的一次性定义应停用，enabled=%d", en)
	}
}

// TestSchedFireDuePrefetchesNext 认领路径预生成：宽限内到期的 pending 被 schedFireDue
// 原子认领为 running 后，立即预生成下一条 pending（时刻在未来、task_id 已回写），
// 并经 schedStartRun 注入点起后台执行。
func TestSchedFireDuePrefetchesNext(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-fire-prefetch", "认领预生成闹钟", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "2", "")
	def, _ = schedLoadDef(def.ID)

	started := make(chan schedExec, 1)
	stubSchedStartRun(t, func(ex schedExec, _ schedDef) { started <- ex })
	execID, _ := schedTestPendingExec(t, def, time.Now().UTC().Add(-10*time.Second))

	schedFireDue()

	if got := schedExecStatus(t, execID); got != "running" {
		t.Fatalf("到期记录应被认领为 running，实际 %q", got)
	}
	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("认领成功后应预生成恰一条 pending，实际 %d 条", n)
	}
	next := schedTestPendingAt(t, def.ID)
	if !next.After(time.Now().UTC()) {
		t.Errorf("预生成的下一条应在未来，实际 %s", next)
	}
	var taskID string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
	if taskID == "" {
		t.Error("预生成的 pending 应预创建 planning 任务并回写 task_id")
	}
	select {
	case ex := <-started:
		if ex.ID != execID {
			t.Errorf("schedStartRun 应以被认领的记录起跑: want %d got %d", execID, ex.ID)
		}
	default:
		t.Error("认领成功后应经 schedStartRun 起后台执行")
	}
}
