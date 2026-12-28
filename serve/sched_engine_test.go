package serve

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// setupSchedEngineEnv 准备调度器测试环境（botany.db 已建表）。
func setupSchedEngineEnv(t *testing.T) {
	t.Helper()
	loadConfig(18943, t.TempDir())
}

// schedTestDef 插入一条 once 定义；enabled 决定调度器是否看它。
func schedTestDef(t *testing.T, id string, enabled int, onceAt int64) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO scheduled_tasks (id,user_id,enabled,name,prompt,repeat_type,once_at)
		VALUES (?, '1', ?, 'test', 'do something', 'once', ?)`, id, enabled, onceAt)
}

// schedTestExec 插入一条待执行记录，返回其 ID。
func schedTestExec(t *testing.T, schedID string, scheduledAt int64) int64 {
	t.Helper()
	res := dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id,scheduled_at,status)
		VALUES (?, ?, 'pending')`, schedID, scheduledAt)
	return dbop.LastInsertId(res)
}

// schedExecStatus 读回执行记录状态。
func schedExecStatus(t *testing.T, id int64) string {
	t.Helper()
	rec := dbop.QueryRow(cf.DB(), `SELECT status FROM schedule_exec WHERE id=?`, id)
	return rec.Str("status")
}

func TestSchedClaimExecCAS(t *testing.T) {
	setupSchedEngineEnv(t)
	id := schedTestExec(t, "sched-cas", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix())
	if !schedClaimExec(id) {
		t.Fatal("首次认领应成功")
	}
	if got := schedExecStatus(t, id); got != "running" {
		t.Fatalf("认领后状态应为 running，实际 %q", got)
	}
	if schedClaimExec(id) {
		t.Fatal("重复认领应失败（CAS 只允许一条路径拿走）")
	}
}

func TestSchedFireDue(t *testing.T) {
	if schedScanInterval != 30*time.Second {
		t.Fatalf("扫描周期应为 30s，实际 %v", schedScanInterval)
	}
	setupSchedEngineEnv(t)
	stubSchedStartRun(t, func(schedExec, schedDef) {})
	now := time.Now().UTC()
	// due 落在错过宽限窗口内（schedMissedGrace = 1min）：正常抖动照常触发。
	// 超过宽限的过期记录走「错过不补」，见 TestSchedFireDueDropsMissed。
	due := now.Add(-10 * time.Second).Unix()
	future := now.Add(5 * time.Minute).Unix()

	schedTestDef(t, "sched-due", 1, future)
	dueID := schedTestExec(t, "sched-due", due)

	schedTestDef(t, "sched-future", 1, future)
	futureID := schedTestExec(t, "sched-future", future)

	schedTestDef(t, "sched-off", 0, due)
	offID := schedTestExec(t, "sched-off", due)

	schedFireDue()

	if got := schedExecStatus(t, dueID); got != "running" {
		t.Fatalf("到期记录应被认领为 running，实际 %q", got)
	}
	if got := schedExecStatus(t, futureID); got != "pending" {
		t.Fatalf("未到期记录不应被认领，实际 %q", got)
	}
	if got := schedExecStatus(t, offID); got != "pending" {
		t.Fatalf("已停用定义对应的记录不应被认领，实际 %q", got)
	}
}

func TestSchedLoopStopsOnCancel(t *testing.T) {
	setupSchedEngineEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	done := make(chan struct{})
	go func() {
		schedLoop(ctx)
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("调度循环未在 ctx 取消后退出")
	}
}

// schedTestRunningExec 建一条 running 执行记录（含占位任务与执行会话），返回记录与记录 ID。
func schedTestRunningExec(t *testing.T, def schedDef) (schedExec, int64) {
	t.Helper()
	taskID, err := tasksStore.CreateScheduledTask(def.ID, def.Name, "等待调度", "")
	if err != nil {
		t.Fatalf("建占位任务失败: %v", err)
	}
	execID := schedTestExec(t, def.ID, time.Now().Unix())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET task_id=?, status='running' WHERE id=?`, taskID, execID)
	_, sid, err := schedEnsureSession(schedExec{ID: execID, ScheduleID: def.ID}, def)
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	schedMarkExec(execID, taskID, sid)
	ex, err := schedLoadExec(execID)
	if err != nil {
		t.Fatalf("读执行记录失败: %v", err)
	}
	return ex, execID
}

// schedTestRecoverHistory 往会话历史里写 n 条带恢复前缀的 user 消息。自愈次数按
// user 消息条数推算（条数 − 1），调用方需要 n 次自愈时应写 n+1 条。
func schedTestRecoverHistory(t *testing.T, uid uint64, sid string, n int) {
	t.Helper()
	dir := SessionDir(LoginOf(uid), sid)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("建会话目录失败: %v", err)
	}
	var b strings.Builder
	for range n {
		b.WriteString(`{"role":"user","content":[{"type":"text","text":"[sched-recover] 恢复"}]}` + "\n")
	}
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), []byte(b.String()), 0o644); err != nil {
		t.Fatalf("写会话历史失败: %v", err)
	}
}

// schedTestAgeSession 把会话心跳往前拨 minutes 分钟（模拟回合早已停摆）。
func schedTestAgeSession(t *testing.T, sid string, minutes int) {
	t.Helper()
	dbop.Exec(cf.DB(), `UPDATE sessions SET updated=? WHERE id=?`,
		time.Now().Add(-time.Duration(minutes)*time.Minute).Unix(), sid)
}

// schedTestNoTurn 断言自愈没有起回合；stub 至少被调用则 channel 有值。
func schedTestNoTurn(t *testing.T, calls chan string) {
	t.Helper()
	select {
	case content := <-calls:
		t.Fatalf("不应起恢复回合，实际收到 %q", content)
	default:
	}
}

// TestSchedShouldRecover 阈值判定：阈值内不动、首次超时推一把、已自愈阈值翻倍、额度用尽收敛。
func TestSchedShouldRecover(t *testing.T) {
	const T = 5 * time.Minute
	cases := []struct {
		idle time.Duration
		n    int
		want schedAction
	}{
		{T, 0, schedStay},
		{T + time.Second, 0, schedPush},
		{2 * T, 1, schedStay},
		{2*T + time.Second, 1, schedPush},
		{2 * T, 2, schedStay},
		{2*T + time.Second, 2, schedGiveUp},
	}
	for _, c := range cases {
		if got := schedShouldRecover(c.idle, T, c.n); got != c.want {
			t.Fatalf("idle=%v n=%d: got %v want %v", c.idle, c.n, got, c.want)
		}
	}
	if got := schedTimeout(schedDef{TimeoutMinutes: 0}); got != 5*time.Minute {
		t.Fatalf("未设置超时应用默认 5 分钟，实际 %v", got)
	}
	if got := schedTimeout(schedDef{TimeoutMinutes: 30}); got != 30*time.Minute {
		t.Fatalf("超时阈值应取定义值，实际 %v", got)
	}
}

// TestSchedRecoverClosesFinishedExec task 已终态：执行记录收敛为 done，once 定义停用、不再起回合。
func TestSchedRecoverClosesFinishedExec(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(time.Minute).Unix()
	def := schedTestDefRow(t, uid, "sched-rec-done", "巡检", "检查服务", "once", &onceAt)
	ex, execID := schedTestRunningExec(t, def)
	if err := tasksStore.SetStatus(ex.TaskID.String, task.StatusDone, ""); err != nil {
		t.Fatalf("置终态失败: %v", err)
	}
	calls := make(chan string, 1)
	stubSchedRunTurn(t, func(_ uint64, _, content, _, _ string, _ chatParam) { calls <- content })

	schedRecover()

	if got := schedExecStatus(t, execID); got != "done" {
		t.Fatalf("task 已终态时执行记录应收敛为 done，实际 %q", got)
	}
	if enabled := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); enabled != 0 {
		t.Fatalf("once 跑完定义应置 enabled=0，实际 %d", enabled)
	}
	schedTestNoTurn(t, calls)
}

// TestSchedRecoverPushesTurn 会话超时且无活跃回合：起一个带恢复前缀的回合，延续原会话。
func TestSchedRecoverPushesTurn(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-rec-push", "巡检", "检查服务", "daily", nil)
	ex, _ := schedTestRunningExec(t, def)
	schedTestAgeSession(t, ex.SessionID.String, 8) // 超过 5 分钟阈值

	got := make(chan string, 1)
	stubSchedRunTurn(t, func(_ uint64, _, content, _, _ string, _ chatParam) { got <- content })
	schedRecover()

	select {
	case content := <-got:
		if !strings.HasPrefix(content, schedRecoverPrefix) {
			t.Fatalf("恢复回合指令应以 %q 开头：%q", schedRecoverPrefix, content)
		}
		if !strings.Contains(content, ex.TaskID.String) {
			t.Fatalf("恢复指令应指向 task %s：%q", ex.TaskID.String, content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("超过阈值应起一个恢复回合")
	}
}

// TestSchedRecoverWaitsBusyTurn 旧回合仍在跑：先 Cancel（等同用户点停止），等 IsActive 翻 false 再接管。
func TestSchedRecoverWaitsBusyTurn(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-rec-busy", "巡检", "检查服务", "daily", nil)
	ex, _ := schedTestRunningExec(t, def)
	sid := ex.SessionID.String
	schedTestAgeSession(t, sid, 8)

	canceled := make(chan struct{})
	var regID uint64
	regID = Register(sid, func() { Unregister(sid, regID); close(canceled) })
	t.Cleanup(func() { Unregister(sid, regID) })

	got := make(chan string, 1)
	stubSchedRunTurn(t, func(_ uint64, _, content, _, _ string, _ chatParam) { got <- content })
	schedRecover()

	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("旧回合仍在跑时应先 Cancel")
	}
	select {
	case content := <-got:
		if !strings.HasPrefix(content, schedRecoverPrefix) {
			t.Fatalf("接管回合指令应以 %q 开头：%q", schedRecoverPrefix, content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("旧回合退出后应起恢复回合")
	}
}

// TestSchedRecoverGiveUp 自愈额度用尽：task 置 done（失败也是 done）、结果色记红、发红通知、执行记录收尾、不起回合。
func TestSchedRecoverGiveUp(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(time.Minute).Unix()
	def := schedTestDefRow(t, uid, "sched-rec-giveup", "巡检", "检查服务", "once", &onceAt)
	ex, execID := schedTestRunningExec(t, def)
	schedTestRecoverHistory(t, uid, ex.SessionID.String, schedRecoverMax+1)
	schedTestAgeSession(t, ex.SessionID.String, 12) // 超过 2×5 分钟阈值

	calls := make(chan string, 1)
	stubSchedRunTurn(t, func(_ uint64, _, content, _, _ string, _ chatParam) { calls <- content })
	schedRecover()

	status, class := schedTestTaskStatus(t, ex.TaskID.String)
	if status != task.StatusDone {
		t.Fatalf("额度用尽应置 done（失败也是 done，不用 onhold/abandoned），实际 %s", status)
	}
	if class != task.ResultClassRed {
		t.Fatalf("额度用尽结果色应为 %s，实际 %q", task.ResultClassRed, class)
	}
	reason := dbop.QueryRow(tasksStore.DB(), `SELECT status_reason FROM tasks WHERE task_id=?`, ex.TaskID.String).Str("status_reason")
	if !strings.Contains(reason, "自愈耗尽") {
		t.Fatalf("status_reason 应写明自愈耗尽，实际 %q", reason)
	}
	if got := schedExecStatus(t, execID); got != "done" {
		t.Fatalf("额度用尽后执行记录应收尾为 done，实际 %q", got)
	}
	if enabled := dbop.QueryRow(cf.DB(), `SELECT enabled FROM scheduled_tasks WHERE id=?`, def.ID).Int("enabled"); enabled != 0 {
		t.Fatalf("once 定义应收尾置 enabled=0，实际 %d", enabled)
	}
	n := dbop.QueryRow(cf.DB(), `SELECT head,body,level FROM notifications WHERE class=?`, task.ResultClassRed)
	if n["head"] == nil || !strings.Contains(n.Str("body"), "按失败结束") {
		t.Fatalf("应发一条红通知，实际 %v", n)
	}
	if int(n.Int("level")) != notifImportant {
		t.Fatalf("红通知应按重要通知展示，实际 level=%d", n.Int("level"))
	}
	schedTestNoTurn(t, calls)
}

// TestSchedClaimExecConcurrent 并发抢同一条待执行记录：CAS 保证只有一路认领成功。
func TestSchedClaimExecConcurrent(t *testing.T) {
	setupSchedEngineEnv(t)
	id := schedTestExec(t, "sched-cas-conc", time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix())

	const racers = 8
	var wg sync.WaitGroup
	var mu sync.Mutex
	won := 0
	for range racers {
		wg.Go(func() {
			if schedClaimExec(id) {
				mu.Lock()
				won++
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	if won != 1 {
		t.Fatalf("%d 路并发认领应只有 1 路成功，实际 %d", racers, won)
	}
	if got := schedExecStatus(t, id); got != "running" {
		t.Fatalf("认领后状态应为 running，实际 %q", got)
	}
}

// TestSchedCountRecover 自愈次数只数带固定前缀的 user 消息，普通用户消息不计；会话缺失返回 0。
func TestSchedCountRecover(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-count", "巡检", "检查服务", "daily", nil)
	if _, _, err := schedEnsureSession(schedExec{ID: 11, ScheduleID: def.ID}, def); err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	sid := dbop.QueryRow(cf.DB(), `SELECT id FROM sessions WHERE origin=? ORDER BY rowid DESC LIMIT 1`,
		sessionOriginScheduled).Str("id")

	schedTestRecoverHistory(t, uid, sid, schedRecoverMax)
	f, err := os.OpenFile(filepath.Join(SessionDir(LoginOf(uid), sid), "history.jsonl"),
		os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatalf("打开会话历史失败: %v", err)
	}
	if _, err := f.WriteString(`{"role":"user","content":[{"type":"text","text":"请再检查一次"}]}` + "\n"); err != nil {
		f.Close()
		t.Fatalf("写会话历史失败: %v", err)
	}
	f.Close()

	if n := schedCountRecover(uid, sid); n != schedRecoverMax {
		t.Fatalf("应只数出 %d 次自愈，实际 %d", schedRecoverMax, n)
	}
	if n := schedCountRecover(uid, "sid-none"); n != 0 {
		t.Fatalf("会话不存在应返回 0，实际 %d", n)
	}
}

// TestSchedRecoverWaitsClaimWindow 刚认领、尚未建好会话的执行记录（session_id 为空）不能被
// 自愈当成「现场已丢」立刻重推回合：同一轮扫描 fire 后紧接着就会跑 recover，否则一次触发会
// 被重复执行（两个回合、两条通知）。初始化窗口以执行记录 updated 为锚点，超过阈值才接管。
func TestSchedRecoverWaitsClaimWindow(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	onceAt := time.Now().UTC().Add(time.Minute).Unix()
	def := schedTestDefRow(t, uid, "sched-claim", "巡检", "检查服务", "once", &onceAt)

	// 插一条 running、无 session_id 的执行记录；age 决定它「刚认领」还是「早就没了现场」。
	insertClaimed := func(age time.Duration) string {
		t.Helper()
		taskID, err := tasksStore.CreateScheduledTask(def.ID, def.Name, "等待调度", "")
		if err != nil {
			t.Fatalf("建占位任务失败: %v", err)
		}
		now := time.Now()
		dbop.Exec(cf.DB(), `INSERT INTO schedule_exec
			(schedule_id,scheduled_at,task_id,status,created,updated)
			VALUES (?,?,?,'running',?,?)`,
			def.ID, now.Unix(), taskID, now.Add(age).Unix(), now.Add(age).Unix())
		return taskID
	}

	calls := make(chan string, 2)
	stubSchedRunTurn(t, func(_ uint64, _, content, _, _ string, _ chatParam) { calls <- content })

	insertClaimed(0) // 刚认领：初始化中
	schedRecover()
	schedTestNoTurn(t, calls)

	insertClaimed(-10 * time.Minute) // 认领超过一个超时阈值仍无会话：现场已丢
	schedRecover()
	select {
	case content := <-calls:
		if !strings.HasPrefix(content, schedRecoverPrefix) {
			t.Fatalf("接管回合指令应以 %q 开头：%q", schedRecoverPrefix, content)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("认领已超阈值仍无会话时应起接管回合")
	}
}

// TestSchedNotifyForDef 通知定向：私有任务只发创建者，公共任务发全体，
// 无主（user_id 解析失败）不发通知只写日志。
func TestSchedNotifyForDef(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	// 第二个普通用户
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('schednother', 'x', 0, 'SchedNother')`)
	uid2 := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE login='schednother'`).Uint("id")

	countFor := func(uid uint64) int {
		return int(dbop.QueryRow(cf.DB(), `SELECT COUNT(*) c FROM notifications WHERE target=?`,
			int(uid)).Int("c"))
	}

	// 私有：只有创建者收到
	dbop.Exec(cf.DB(), `DELETE FROM notifications`)
	priv := schedDef{ID: "n-priv", UserID: strconv.FormatUint(uid, 10), Name: "私有", IsPublic: false}
	if err := schedNotifyForDef(priv, task.ResultClassRed, "h", "b"); err != nil {
		t.Fatalf("private notify: %v", err)
	}
	if n := countFor(uid); n != 1 {
		t.Errorf("私有应只发创建者 1 条，实际 %d", n)
	}
	if n := countFor(uid2); n != 0 {
		t.Errorf("私有不应发给其他用户，实际 %d", n)
	}

	// 公共：全体收到
	dbop.Exec(cf.DB(), `DELETE FROM notifications`)
	pub := schedDef{ID: "n-pub", UserID: strconv.FormatUint(uid, 10), Name: "公共", IsPublic: true}
	if err := schedNotifyForDef(pub, task.ResultClassRed, "h", "b"); err != nil {
		t.Fatalf("public notify: %v", err)
	}
	if n := countFor(uid); n != 1 {
		t.Errorf("公共应发创建者，实际 %d", n)
	}
	if n := countFor(uid2); n != 1 {
		t.Errorf("公共应发其他用户，实际 %d", n)
	}

	// 无主：user_id 非法，不发通知
	dbop.Exec(cf.DB(), `DELETE FROM notifications`)
	orphan := schedDef{ID: "n-orphan", UserID: "999999", Name: "无主", IsPublic: false}
	if err := schedNotifyForDef(orphan, task.ResultClassRed, "h", "b"); err != nil {
		t.Fatalf("orphan notify: %v", err)
	}
	if n := countFor(uid) + countFor(uid2); n != 0 {
		t.Errorf("无主定义不应发任何通知，实际 %d", n)
	}
}
