package serve

import (
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// schedTestExecsOf 数某个定义名下指定状态的执行记录条数。
func schedTestExecsOf(t *testing.T, schedID, status string) int {
	t.Helper()
	n := dbop.QueryRow(cf.DB(),
		`SELECT COUNT(*) c FROM schedule_exec WHERE schedule_id=? AND status=?`, schedID, status).Int("c")
	return int(n)
}

// schedTestSetRule 给定义补上排期规则文本（schedTestDefRow 只写 repeat_type）。
func schedTestSetRule(t *testing.T, schedID, repeatEvery, timeOfDay string) {
	t.Helper()
	dbop.Exec(cf.DB(), `UPDATE scheduled_tasks SET repeat_every=?, time_of_day=? WHERE id=?`,
		repeatEvery, timeOfDay, schedID)
}

// TestSchedEnsureNextCreatesPending 兜底排期：enabled 的周期定义丢了 pending 时补上一条，
// 并预创建 planning 任务；重复执行保持幂等（始终至多一条 pending）。
func TestSchedEnsureNextCreatesPending(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-ensure-daily", "兜底闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")

	schedEnsureNext()

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("缺 pending 时应补一条，实际 %d 条", n)
	}
	var taskID string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
	if taskID == "" {
		t.Error("补上的 pending 应预创建 planning 任务并回写 task_id")
	}

	// 幂等：再跑一轮（乃至多轮）不得产生第二条 pending。
	schedEnsureNext()
	schedEnsureNext()
	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Errorf("重复兜底应保持幂等，实际 %d 条 pending", n)
	}
}

// TestSchedEnsureNextSkipsExisting 已有 pending 时不补排（幂等）；running 且无 pending
// 时补一条——认领时预生成保证 running 期间必有 pending，这里只兜异常缺失的底。
func TestSchedEnsureNextSkipsExisting(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	defPending := schedTestDefRow(t, uid, "sched-ensure-has-pending", "已有pending", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, defPending.ID, "2", "")
	schedTestPendingExec(t, defPending, time.Now().UTC().Add(time.Hour))

	defRunning := schedTestDefRow(t, uid, "sched-ensure-has-running", "正在跑", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, defRunning.ID, "2", "")
	runID, _ := schedTestPendingExec(t, defRunning, time.Now().UTC().Add(-time.Hour))
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, runID)

	schedEnsureNext()

	if n := schedTestExecsOf(t, defPending.ID, "pending"); n != 1 {
		t.Errorf("已有 pending 时不应再补，实际 %d 条", n)
	}
	if n := schedTestExecsOf(t, defRunning.ID, "running"); n != 1 {
		t.Errorf("running 记录不应被兜底逻辑改动，实际 %d 条", n)
	}
	if n := schedTestExecsOf(t, defRunning.ID, "pending"); n != 1 {
		t.Errorf("running 且无 pending 时应补一条，实际 %d 条", n)
	}
}

// TestSchedEnsureNextSkipsDisabled 停用的定义不排期（否则停用后还会跑）。
func TestSchedEnsureNextSkipsDisabled(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-ensure-off", "停用闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")
	dbop.Exec(cf.DB(), `UPDATE scheduled_tasks SET enabled=0 WHERE id=?`, def.ID)

	schedEnsureNext()

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("停用的定义不应排期，实际 %d 条 pending", n)
	}
}

// TestSchedEnsureNextInvalidRule 规则文本非法时不猜默认值、不插永不触发的 pending，只告警。
func TestSchedEnsureNextInvalidRule(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-ensure-bad", "坏规则", "巡检", schedRepeatHourly, nil)
	schedTestSetRule(t, def.ID, "abc", "") // hourly 的 repeat_every 必须是 1..24

	schedEnsureNext()

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 0 {
		t.Errorf("规则非法时不应插入 pending，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
		t.Errorf("规则非法不应停用定义（调度器不是法官），enabled=%d", en)
	}
}

// TestSchedEnsureOnce 一次性定义的兜底：once_at 已过 → 关停定义保留行；仍在未来 → 补 pending；
// 已触发过（存在非 pending 记录）→ 不重排，同样关停。
func TestSchedEnsureOnce(t *testing.T) {
	uid, _ := setupTasksEnv(t)

	past := time.Now().UTC().Add(-time.Hour).Unix()
	expired := schedTestDefRow(t, uid, "sched-ensure-once-past", "过期一次性", "提醒", schedRepeatOnce, &past)

	future := time.Now().UTC().Add(time.Hour).Unix()
	upcoming := schedTestDefRow(t, uid, "sched-ensure-once-future", "未来一次性", "提醒", schedRepeatOnce, &future)

	firedAt := time.Now().UTC().Add(-2 * time.Hour).Unix()
	fired := schedTestDefRow(t, uid, "sched-ensure-once-fired", "跑过的一次性", "提醒", schedRepeatOnce, &firedAt)
	doneID, _ := schedTestPendingExec(t, fired, time.Now().UTC().Add(-2*time.Hour))
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='done' WHERE id=?`, doneID)

	schedEnsureNext()

	if n := schedTestExecsOf(t, expired.ID, "pending"); n != 0 {
		t.Errorf("过期的 once 不应补 pending，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, expired.ID).Int("enabled"); en != 0 {
		t.Errorf("过期的 once 应关停定义，enabled=%d", en)
	}
	if n := schedTestExecsOf(t, upcoming.ID, "pending"); n != 1 {
		t.Errorf("未来的 once 应补一条 pending，实际 %d 条", n)
	}
	if n := schedTestExecsOf(t, fired.ID, "pending"); n != 0 {
		t.Errorf("已触发过的 once 不应重排，实际 %d 条", n)
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, fired.ID).Int("enabled"); en != 0 {
		t.Errorf("已触发过的 once 应关停定义，enabled=%d", en)
	}
}

// TestSchedTickEnsuresNext 扫描层接入：schedTick 里兜底排期确实会被调用。
func TestSchedTickEnsuresNext(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-ensure-tick", "扫描兜底", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")

	schedTick()

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Errorf("schedTick 应兜底补一条 pending，实际 %d 条", n)
	}
}
