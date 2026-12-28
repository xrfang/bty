package serve

import (
	"database/sql"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// schedTestPendingExec 插入一条 pending exec 并立即预创建 planning 任务，返回
// exec id 与 task id（模拟 schedOnSaved / schedFinishExec 预生成后的库内状态）。
func schedTestPendingExec(t *testing.T, def schedDef, at time.Time) (int64, string) {
	t.Helper()
	execID := schedInsertExec(def.ID, at)
	if execID <= 0 {
		t.Fatal("插入 pending exec 失败")
	}
	schedCreatePendingTask(def.ID, execID, def, at)
	var taskID string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE id=?`, execID),
		func(r dbop.Record) bool { taskID = r.Str("task_id"); return true })
	if taskID == "" {
		t.Fatal("预创建后 exec 未回写 task_id")
	}
	return execID, taskID
}

// TestSchedCreatePendingTask 预创建：exec 回写 task_id，任务为 planning 态，
// 标题含定义名与计划触发时刻。
func TestSchedCreatePendingTask(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-pre", "预建闹钟", "巡检", "once", nil)
	at := time.Now().UTC().Add(time.Hour)
	execID, taskID := schedTestPendingExec(t, def, at)

	st, _, err := tasksStore.StatusOf(taskID)
	if err != nil {
		t.Fatalf("预创建任务应存在: %v", err)
	}
	if st != task.StatusPlanning {
		t.Fatalf("预创建任务应为 planning，实际 %s", st)
	}
	d, _, _, err := tasksStore.Detail(taskID)
	if err != nil {
		t.Fatalf("读详情失败: %v", err)
	}
	if d.Title != "预建闹钟 · 下次 "+at.In(time.Local).Format("2006-01-02 15:04") {
		t.Fatalf("标题应含定义名与触发时刻：%q", d.Title)
	}
	if execID <= 0 {
		t.Fatal("exec id 异常")
	}
}

// TestSchedDeletePendingExecs 清 pending 时连带物理删除预创建任务；
// 已进入 running 的任务不受影响。
func TestSchedDeletePendingExecs(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-del", "待删闹钟", "巡检", "once", nil)
	at := time.Now().UTC().Add(time.Hour)

	// pending exec + planning 任务 → 一并删除
	_, planningID := schedTestPendingExec(t, def, at)
	// running exec + running 任务 → 保留
	runExec := schedInsertExec(def.ID, at)
	runTask, err := tasksStore.CreateScheduledTask(def.ID, "运行中", "x", "")
	if err != nil {
		t.Fatalf("建 running 任务失败: %v", err)
	}
	if err := tasksStore.StartScheduledTask(runTask); err != nil {
		t.Fatalf("推 running 失败: %v", err)
	}
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running', task_id=? WHERE id=?`, runTask, runExec)

	schedDeletePendingExecs(def.ID)

	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID).Int("c"); n != 0 {
		t.Fatalf("pending exec 应被清空，剩 %d", n)
	}
	if _, _, err := tasksStore.StatusOf(planningID); err == nil {
		t.Fatal("预创建的 planning 任务应被物理删除")
	}
	if st, _, err := tasksStore.StatusOf(runTask); err != nil || st != task.StatusRunning {
		t.Fatalf("running 任务不应被删除: st=%s err=%v", st, err)
	}
	// 清 pending 只动 pending：同定义 running 的 exec 记录必须保留（正在跑的那次照旧收尾）。
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM schedule_exec WHERE schedule_id=? AND status='running'`, def.ID).Int("c"); n != 1 {
		t.Fatalf("清 pending 后同定义 running 的 exec 记录应保留，实际 %d 条", n)
	}
}

// TestSchedEnsureTaskPlanningResume 预创建的 planning 任务在触发时被沿用：
// 同一 task_id，状态推入 running，不重复立项。
func TestSchedEnsureTaskPlanningResume(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-resume", "沿用闹钟", "巡检", "once", nil)
	_, taskID := schedTestPendingExec(t, def, time.Now().UTC().Add(time.Hour))

	got, err := schedEnsureTask(schedExec{ID: 1, ScheduleID: def.ID,
		TaskID: sql.NullString{String: taskID, Valid: true}}, def)
	if err != nil {
		t.Fatalf("schedEnsureTask 失败: %v", err)
	}
	if got != taskID {
		t.Fatalf("应沿用预创建任务 %q，实际新建 %q", taskID, got)
	}
	if st, _, _ := tasksStore.StatusOf(taskID); st != task.StatusRunning {
		t.Fatalf("沿用后应推入 running，实际 %s", st)
	}
}

// TestSchedOnSaved 保存定义即立项：once 定义保存后产生一条 pending exec，
// 其 task_id 指向 planning 任务；再次保存（编辑）时旧 pending 与旧任务被替换。
func TestSchedOnSaved(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(2 * time.Hour).Unix()
	def := schedTestDefRow(t, uid, "sched-saved", "保存即立项", "巡检", "once", &onceAt)
	def.OnceAt = sql.NullInt64{Int64: onceAt, Valid: true}

	schedOnSaved(def, false)

	var execID int64
	var oldTask string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT id,task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { execID = r.Int("id"); oldTask = r.Str("task_id"); return true })
	if execID == 0 || oldTask == "" {
		t.Fatalf("保存后应有 pending exec 且已立项: exec=%d task=%q", execID, oldTask)
	}
	if st, _, _ := tasksStore.StatusOf(oldTask); st != task.StatusPlanning {
		t.Fatalf("预创建任务应为 planning，实际 %s", st)
	}

	// 编辑：旧 pending 与旧 planning 任务被物理删除，换新的
	schedOnSaved(def, false)
	if n := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID).Int("c"); n != 1 {
		t.Fatalf("编辑后应恰有一条 pending，实际 %d", n)
	}
	if _, _, err := tasksStore.StatusOf(oldTask); err == nil {
		t.Fatal("编辑后旧预创建任务应被物理删除")
	}
	var newTask string
	dbop.FetchRow(dbop.Query(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID),
		func(r dbop.Record) bool { newTask = r.Str("task_id"); return true })
	if newTask == "" || newTask == oldTask {
		t.Fatalf("编辑后应立项新任务，实际 %q", newTask)
	}
}

// TestNotifyResultLevelFixed level 收敛后 notifyResult 一律 notifImportant。
func TestNotifyResultLevelFixed(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	_ = uid
	read := func() int {
		t.Helper()
		return int(dbop.QueryRow(cf.DB(),
			`SELECT level FROM notifications ORDER BY created DESC, rowid DESC LIMIT 1`).Int("level"))
	}
	for _, class := range []string{task.ResultClassGreen, task.ResultClassYellow, task.ResultClassRed} {
		if err := notifyResult(class, "h", "b"); err != nil {
			t.Fatalf("notifyResult 失败: %v", err)
		}
		if lv := read(); lv != notifImportant {
			t.Fatalf("class=%s 应固定为 %d，实际 %d", class, notifImportant, lv)
		}
	}
}
