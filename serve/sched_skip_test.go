package serve

import (
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// TestSchedHasRunning 同定义串行的判定：只有该定义自己名下有 running 才算在跑，
// 别的定义的 running 不影响。
func TestSchedHasRunning(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	defA := schedTestDefRow(t, uid, "sched-busy-a", "闹钟A", "巡检", schedRepeatHourly, nil)
	defB := schedTestDefRow(t, uid, "sched-busy-b", "闹钟B", "巡检", schedRepeatHourly, nil)

	if schedHasRunning(defA.ID) {
		t.Error("没有任何执行记录时不应判定为在跑")
	}
	execA, _ := schedTestPendingExec(t, defA, time.Now().UTC())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, execA)

	if !schedHasRunning(defA.ID) {
		t.Error("该定义名下有 running 记录时应判定为在跑")
	}
	if schedHasRunning(defB.ID) {
		t.Error("别的定义的 running 不应影响本定义")
	}
}

// TestSchedDropSkipped 被跳过的 pending：exec 行与预创建 planning 任务一并清掉，
// 定义保持启用（下一条由排期补上）；同定义的 running 记录不受影响。
func TestSchedDropSkipped(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-skip", "叠加闹钟", "巡检", schedRepeatHourly, nil)

	runningID, _ := schedTestPendingExec(t, def, time.Now().UTC().Add(-time.Hour))
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, runningID)

	at := time.Now().UTC().Add(-10 * time.Second)
	execID, taskID := schedTestPendingExec(t, def, at)
	ex := schedExec{ID: execID, ScheduleID: def.ID, ScheduledAt: at.Unix(), Status: "pending"}
	ex.TaskID.Valid, ex.TaskID.String = true, taskID

	schedDropSkipped(ex)

	if schedTestExecExists(t, execID) {
		t.Error("被跳过的 pending exec 应被删除")
	}
	if _, _, err := tasksStore.StatusOf(taskID); err == nil {
		t.Error("被跳过的预创建 planning 任务应被物理删除")
	}
	if !schedTestExecExists(t, runningID) {
		t.Error("同定义的 running 记录不应被误删")
	}
	if en := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); en != 1 {
		t.Errorf("跳过不应停用定义，enabled=%d", en)
	}
}

// TestSchedFireDueSkipsBusy 到期扫描接入：同定义已有 running 时，到期的 pending
// 不被认领执行，而是按「跳过」丢弃。
func TestSchedFireDueSkipsBusy(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	stubSchedStartRun(t, func(schedExec, schedDef) {})
	def := schedTestDefRow(t, uid, "sched-skip-fire", "叠加闹钟", "巡检", schedRepeatHourly, nil)

	runningID, _ := schedTestPendingExec(t, def, time.Now().UTC().Add(-time.Hour))
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running' WHERE id=?`, runningID)

	// 到期但未超过错过宽限（1 分钟），确保走的是「跳过」而不是「错过」分支。
	at := time.Now().UTC().Add(-10 * time.Second)
	execID, taskID := schedTestPendingExec(t, def, at)

	schedFireDue()

	if schedTestExecExists(t, execID) {
		t.Error("同定义已有 running 时，到期的 pending 应被跳过并删除")
	}
	if st, _, err := tasksStore.StatusOf(taskID); err == nil && st == task.StatusRunning {
		t.Error("被跳过的 pending 不应被执行")
	}
	if !schedTestExecExists(t, runningID) {
		t.Error("running 记录不应被跳过逻辑误删")
	}
}
