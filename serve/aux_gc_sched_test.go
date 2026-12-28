package serve

import (
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// schedGCTask 直接往 tasks.db 插一条「可被清理条件命中」的任务行。
// ageDays 由当前时间倒推，避免测试里维护绝对时间。
func schedGCTask(t *testing.T, taskID, schedID, status string, pinned, ageDays int) {
	t.Helper()
	dbop.Exec(tasksStore.DB(), `INSERT INTO tasks
		(task_id, sync_key, workdir, title, description, status, auto_advance, pinned, sched_id, updated)
		VALUES (?, '', '', ?, '由定时任务触发', ?, 1, ?, ?, ?)`,
		taskID, taskID, status, pinned, schedID, time.Now().AddDate(0, 0, -ageDays).Unix())
}

// schedGCExec 直接往主库插一条执行记录（taskID 可为空串=尚无任务的 pending 占位）。
func schedGCExec(t *testing.T, schedID, taskID, status string) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id, scheduled_at, task_id, status)
		VALUES (?, ?, ?, ?)`, schedID, time.Now().Unix(), taskID, status)
}

// countSchedExec 数该定义剩余执行记录。
func countSchedExec(t *testing.T, schedID string) int {
	t.Helper()
	rec := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS n FROM schedule_exec WHERE schedule_id=?`, schedID)
	return int(rec.Int("n"))
}

// schedDefExists 判断定义是否仍在主库。
func schedDefExists(t *testing.T, schedID string) bool {
	t.Helper()
	rec := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS n FROM scheduled_tasks WHERE id=?`, schedID)
	return rec.Int("n") > 0
}

// taskExists 判断 task 是否仍在 tasks.db。
func taskExists(t *testing.T, taskID string) bool {
	t.Helper()
	rec := dbop.QueryRow(tasksStore.DB(), `SELECT COUNT(*) AS n FROM tasks WHERE task_id=?`, taskID)
	return rec.Int("n") > 0
}

// TestGcSchedArtifacts 覆盖按 task TTL 精确回收的边界：只删「即将被 PurgeExpired
// 硬删的那条 task」自己那条 status='done' 的执行记录；pending/running 不被碰到，
// 定义（含 once）一律不动 —— once 定义由 gcOnceSchedDefs 按 once_at 宽限期独立回收。
func TestGcSchedArtifacts(t *testing.T) {
	uid, _ := setupTasksEnv(t)

	future := time.Date(2030, 1, 2, 8, 0, 0, 0, time.UTC).Unix()
	once := schedTestDefRow(t, uid, "sched-gc-once", "一次性巡检", "检查服务", "once", &future)
	daily := schedTestDefRow(t, uid, "sched-gc-daily", "每日巡检", "检查服务", "daily", nil)
	schedGCExec(t, once.ID, "task-once", "done")
	schedGCExec(t, once.ID, "", "pending") // 尚无 task_id 的占位：不得被碰到
	schedGCExec(t, daily.ID, "task-daily", "done")

	schedGCTask(t, "task-once", once.ID, task.StatusDone, 0, 8)
	schedGCTask(t, "task-daily", daily.ID, task.StatusAbandoned, 0, 8)
	schedGCTask(t, "task-pinned", once.ID, task.StatusDone, 1, 8)      // 订住：豁免清理
	schedGCTask(t, "task-fresh", once.ID, task.StatusDone, 0, 1)       // 未超 TTL
	schedGCTask(t, "task-running", daily.ID, task.StatusRunning, 0, 8) // 非终态
	schedGCTask(t, "task-plain", "", task.StatusDone, 0, 8)            // 普通任务，与定时无关

	execCnt := gcSchedArtifacts(time.Now().Unix() - int64(taskTTL.Seconds()))
	if execCnt != 2 {
		t.Fatalf("应只删 2 条已完成执行记录（once/daily 各 1 条），实际 %d", execCnt)
	}
	if n := countSchedExec(t, once.ID); n != 1 {
		t.Fatalf("once 定义的 pending 占位不得被回收，实际剩 %d 条", n)
	}
	for _, id := range []string{once.ID, daily.ID} {
		if !schedDefExists(t, id) {
			t.Fatalf("定义 %s 是还在用的闹钟，task 清理不得删除定义", id)
		}
	}
	// task 本体不归本函数管（由 PurgeExpired 删），此处只验证没被误删。
	if !taskExists(t, "task-once") {
		t.Fatal("task 本体应由 PurgeExpired 删除，gcSchedArtifacts 不得越权")
	}
}

// TestGcSchedArtifactsNoCandidate 无候选时不得动任何库：普通任务与新任务
// 都不产生清理（避免误删仍在使用的执行记录）。
func TestGcSchedArtifactsNoCandidate(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-gc-keep", "每日巡检", "检查服务", "daily", nil)
	schedGCExec(t, def.ID, "task-keep", "done")
	schedGCTask(t, "task-plain2", "", task.StatusDone, 0, 8)
	schedGCTask(t, "task-fresh2", def.ID, task.StatusDone, 0, 1)

	if execCnt := gcSchedArtifacts(time.Now().Unix() - int64(taskTTL.Seconds())); execCnt != 0 {
		t.Fatalf("无候选时应零删除，实际 exec=%d", execCnt)
	}
	if !schedDefExists(t, def.ID) || countSchedExec(t, def.ID) != 1 {
		t.Fatal("无候选时定义与执行记录都必须原样保留")
	}
}

// TestGcOnceSchedDefs once 定义自动删除判据 = once_at 过宽限期（24h）：
// 不看 enabled、不看是否跑过；删定义连带整片删其名下全部执行记录（含 pending）。
// 周期定义一律不碰。
func TestGcOnceSchedDefs(t *testing.T) {
	uid, _ := setupTasksEnv(t)

	past := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	future := time.Date(2030, 1, 2, 8, 0, 0, 0, time.UTC).Unix()
	expired := schedTestDefRow(t, uid, "sched-once-expired", "过期一次性", "检查服务", "once", &past)
	fresh := schedTestDefRow(t, uid, "sched-once-fresh", "未来一次性", "检查服务", "once", &future)
	daily := schedTestDefRow(t, uid, "sched-once-daily", "每日巡检", "检查服务", "daily", nil)
	schedGCExec(t, expired.ID, "task-expired", "done")
	schedGCExec(t, expired.ID, "", "pending") // 未触发的占位也随定义一起删
	schedGCExec(t, fresh.ID, "task-fresh", "done")
	schedGCExec(t, daily.ID, "task-daily", "done")

	execCnt, defCnt := gcOnceSchedDefs()
	if defCnt != 1 || execCnt != 2 {
		t.Fatalf("应删 1 条过宽限期 once 定义及其 2 条执行记录，实际 def=%d exec=%d", defCnt, execCnt)
	}
	if schedDefExists(t, expired.ID) {
		t.Fatal("过宽限期的 once 定义应被自动删除")
	}
	if !schedDefExists(t, fresh.ID) || !schedDefExists(t, daily.ID) {
		t.Fatal("未过宽限期的 once 定义与周期定义不得删除")
	}
	if n := countSchedExec(t, fresh.ID); n != 1 {
		t.Fatalf("未过宽限期 once 定义的执行记录不得被删，实际剩 %d 条", n)
	}
	if n := countSchedExec(t, daily.ID); n != 1 {
		t.Fatalf("周期定义的执行记录不得被删，实际剩 %d 条", n)
	}
}

// TestGcExpiredTasksCascade 走完整清理入口：task 本体按 TTL 硬删，其已完成执行记录
// 随之精确回收；once 定义只按 once_at 宽限期回收（此处 once_at 在未来，故保留），
// 周期定义不因 task 清理被删除。
func TestGcExpiredTasksCascade(t *testing.T) {
	uid, _ := setupTasksEnv(t)

	future := time.Date(2030, 1, 2, 8, 0, 0, 0, time.UTC).Unix()
	once := schedTestDefRow(t, uid, "sched-cas-once", "一次性巡检", "检查服务", "once", &future)
	daily := schedTestDefRow(t, uid, "sched-cas-daily", "每日巡检", "检查服务", "daily", nil)
	schedGCExec(t, once.ID, "task-cas-once", "done")
	schedGCExec(t, daily.ID, "task-cas-daily", "done")

	schedGCTask(t, "task-cas-once", once.ID, task.StatusDone, 0, 8)
	schedGCTask(t, "task-cas-daily", daily.ID, task.StatusDone, 0, 8)
	schedGCTask(t, "task-cas-fresh", daily.ID, task.StatusDone, 0, 1)

	if n := gcExpiredTasks(); n != 2 {
		t.Fatalf("应物理删除 2 条过期任务，实际 %d", n)
	}
	if taskExists(t, "task-cas-once") || taskExists(t, "task-cas-daily") {
		t.Fatal("过期终态任务应被硬删")
	}
	if !taskExists(t, "task-cas-fresh") {
		t.Fatal("未超 TTL 的终态任务不得删除")
	}
	if !schedDefExists(t, once.ID) || !schedDefExists(t, daily.ID) {
		t.Fatal("once 定义只按 once_at 宽限期回收（此处未过期），周期定义不得因 task 清理被删除")
	}
	if countSchedExec(t, once.ID) != 0 || countSchedExec(t, daily.ID) != 0 {
		t.Fatal("过期 task 对应的已完成执行记录应被精确回收")
	}
}
