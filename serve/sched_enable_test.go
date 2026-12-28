package serve

import (
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// schedTestMarkFired 把某定义名下的一条执行记录标成已触发（非 pending）。
func schedTestMarkFired(t *testing.T, schedID string) {
	t.Helper()
	res := dbop.Exec(cf.DB(),
		`UPDATE schedule_exec SET status='done' WHERE schedule_id=? AND status='pending'`, schedID)
	if dbop.RowsAffected(res) == 0 {
		t.Fatalf("定义 %s 名下没有可标记的 pending 记录", schedID)
	}
}

// schedTestEnable 复现 handleSetScheduledTaskEnabled 的启用分支：
// 置 enabled=1，再按 schedRescheduleOnEnable 的决策决定是否 schedOnSaved 重排期。
func schedTestEnable(t *testing.T, schedID string) {
	t.Helper()
	dbop.Exec(cf.DB(), `UPDATE scheduled_tasks SET enabled=1 WHERE id=?`, schedID)
	def, err := schedLoadDef(schedID)
	if err != nil {
		t.Fatalf("读取定义失败: %v", err)
	}
	if schedRescheduleOnEnable(def) {
		schedOnSaved(def, false)
	}
}

// TestSchedEnablePeriodicAfterFired 周期定义跑过一轮后再启用：必须重排期。
// 旧实现用 !schedFired(id) 拦住重排，导致周期定义停用再启用后永不排期。
func TestSchedEnablePeriodicAfterFired(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	for _, tc := range []struct {
		name, id, repeat, every, tod string
	}{
		{"hourly", "sched-enable-hourly", schedRepeatHourly, "2", ""},
		{"daily", "sched-enable-daily", schedRepeatDaily, "", "09:00"},
		{"weekly", "sched-enable-weekly", schedRepeatWeekly, "1", "09:00"},
		{"monthly", "sched-enable-monthly", schedRepeatMonthly, "15", "09:00"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			def := schedTestDefRow(t, uid, tc.id, "跑过的闹钟", "巡检", tc.repeat, nil)
			schedTestSetRule(t, def.ID, tc.every, tc.tod)
			// 跑过一轮：先排一条 pending 再标成已触发。
			schedTestPendingExec(t, def, time.Now().UTC().Add(-time.Hour))
			schedTestMarkFired(t, def.ID)

			schedTestEnable(t, def.ID)

			if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
				t.Fatalf("跑过的周期定义启用后应有且仅有 1 条 pending，实际 %d 条", n)
			}
			var taskID string
			dbop.FetchRow(dbop.Query(cf.DB(),
				`SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
				func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
			if taskID == "" {
				t.Error("重排的 pending 应预创建 planning 任务并回写 task_id")
			}
		})
	}
}

// TestSchedEnablePeriodicReplacesPending 周期定义启用时旧 pending 及其预创建任务作废重算，
// 任意时刻至多一条 pending。
func TestSchedEnablePeriodicReplacesPending(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-enable-replace", "重排闹钟", "巡检", schedRepeatDaily, nil)
	schedTestSetRule(t, def.ID, "", "09:00")
	_, oldTask := schedTestPendingExec(t, def, time.Now().UTC().Add(72*time.Hour))

	schedTestEnable(t, def.ID)

	if n := schedTestExecsOf(t, def.ID, "pending"); n != 1 {
		t.Fatalf("启用后应只有 1 条 pending，实际 %d 条", n)
	}
	var newTask string
	dbop.FetchRow(dbop.Query(cf.DB(),
		`SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { newTask = r.Str("task_id"); return true })
	if newTask == "" || newTask == oldTask {
		t.Errorf("应重排并重建预创建任务，实际 task_id=%q（旧 %q）", newTask, oldTask)
	}
	if st, _, err := tasksStore.StatusOf(oldTask); err == nil && st != "" {
		t.Errorf("旧 pending 的预创建任务应被物理删除，实际状态 %q", st)
	}
}

// TestSchedEnableOnceUnchanged once 语义不变：未触发过可重排，已触发过不重建。
func TestSchedEnableOnceUnchanged(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	future := time.Now().UTC().Add(time.Hour).Unix()
	past := time.Now().UTC().Add(-time.Hour).Unix()

	fresh := schedTestDefRow(t, uid, "sched-enable-once-fresh", "未触发一次性", "巡检", schedRepeatOnce, &future)
	freshDef, err := schedLoadDef(fresh.ID)
	if err != nil {
		t.Fatalf("读取定义失败: %v", err)
	}
	if !schedRescheduleOnEnable(freshDef) {
		t.Error("未触发过的 once 定义启用时应重排期")
	}
	schedOnSaved(freshDef, false)
	if n := schedTestExecsOf(t, fresh.ID, "pending"); n != 1 {
		t.Errorf("未触发过的 once 启用后应有 1 条 pending，实际 %d 条", n)
	}

	fired := schedTestDefRow(t, uid, "sched-enable-once-fired", "已触发一次性", "巡检", schedRepeatOnce, &past)
	schedTestPendingExec(t, fired, time.Now().UTC().Add(-time.Hour))
	schedTestMarkFired(t, fired.ID)
	if schedRescheduleOnEnable(fired) {
		t.Error("已触发过的 once 定义启用时不应重排期")
	}
	schedTestEnable(t, fired.ID)
	if n := schedTestExecsOf(t, fired.ID, "pending"); n != 0 {
		t.Errorf("已触发过的 once 启用后不应有 pending，实际 %d 条", n)
	}
}
