package serve

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	"bty/task"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

const (
	// schedFireBatch 限制单轮最多触发的执行记录数。
	schedFireBatch = 5
)

// schedScanInterval 是调度扫描周期；精度 1 分钟，取 30s 保证触发延迟不超过半个周期。
// 声明为变量仅为了测试缩短周期，运行期不修改。
var schedScanInterval = 30 * time.Second

// schedDef 是调度所需的定时任务定义字段。
type schedDef struct {
	ID, UserID, Name, Prompt string
	ModelID                  int64 // 创建时固化的模型（models.id，隐含供应商）；0 = 未配置（异常/历史态）
	ModelParams              string
	TimeoutMinutes           int
	RepeatType               string
	RepeatEvery, TimeOfDay   sql.NullString
	OnceAt                   sql.NullInt64 // unix 秒（UTC）
	Enabled                  int
	IsPublic                 bool // 公共任务：通知发全体；私有只发创建者
}

// schedExec 是一条执行记录（表内即「这一轮该不该跑」与「跑到哪了」）。
type schedExec struct {
	ID          int64
	ScheduleID  string
	ScheduledAt int64 // unix 秒（UTC）
	TaskID      sql.NullString
	SessionID   sql.NullString
	Status      string
}

// StartScheduler 拉起调度循环；ctx 结束后循环退出（启动流程里以 goroutine 形式调用）。
func StartScheduler(ctx context.Context) {
	go schedLoop(ctx)
}

// schedLoop 每 schedScanInterval 扫一轮；启动后先立即扫一轮，避免进程重启后已到期的记录白等一个周期。
func schedLoop(ctx context.Context) {
	tk := time.NewTicker(schedScanInterval)
	defer tk.Stop()
	for {
		if ctx.Err() != nil {
			return
		}
		schedTick()
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
		}
	}
}

// schedTick 一轮调度：先触发到期记录，再兜底补排期，最后对运行中的记录做自愈判定。
//
// schedEnsureNext 是「丢了 pending 也能自愈」的保证：pending 可能因进程重启、异常删除或
// 历史缺口而丢失，没有这层兜底，周期定义丢一条就永远不再触发。
func schedTick() {
	schedFireDue()
	schedEnsureNext()
	schedRecover()
}

// schedFireDue 扫描到期且定义仍启用的执行记录，逐条原子认领后起后台执行。
func schedFireDue() {
	defer act.Catch(nil)
	now := time.Now().UTC()
	claimed := 0
	for _, ex := range schedPendingExecs() {
		if claimed >= schedFireBatch {
			break
		}
		at := time.Unix(ex.ScheduledAt, 0)
		if at.After(now) {
			continue
		}
		def, err := schedLoadDef(ex.ScheduleID)
		if err != nil {
			chatlog("sched_no_def", "exec", ex.ID, "schedule", ex.ScheduleID, "err", err.Error())
			continue
		}
		// 错过不补：过期的记录不执行，直接丢弃并按相位排下一次（schedDropMissed）。
		if schedMissed(at, now) {
			schedDropMissed(ex, def)
			continue
		}
		// 同定义串行：该定义还有一条在跑，本条判「跳过」——周期叠加时同定义两个会话
		// 会互踩，跳过一条比排队更符合无人值守口径（schedDropSkipped）。
		if schedHasRunning(ex.ScheduleID) {
			schedDropSkipped(ex)
			continue
		}
		if !schedClaimExec(ex.ID) { // 认领失败 = 另一轮或另一次扫描已经拿走
			continue
		}
		claimed++
		chatlog("sched_claim", "exec", ex.ID, "schedule", ex.ScheduleID, "scheduled_at", ex.ScheduledAt)
		// 认领即预生成下一条 pending（不等执行完毕），再起后台执行。
		schedPrefetchNext(ex, def)
		schedStartRun(ex, def)
	}
}

// schedStartRun 起一次执行的后台回合：包级注入点，测试可替换以拦截执行入口。
var schedStartRun = func(ex schedExec, def schedDef) {
	go schedRun(ex, def)
}

// schedMissedGrace 是「错过」的宽限窗口：pending 的计划时刻早于当前时刻超过这个
// 时长即判定错过，不执行。扫描周期是 30s，1 分钟内的正常抖动照常触发。
const schedMissedGrace = time.Minute

// schedMissed 判断一条到期记录是否已错过（纯函数，便于单测）：
// now 晚于计划时刻超过 schedMissedGrace 即算错过，1 分钟内的抖动不算。
func schedMissed(at, now time.Time) bool {
	return now.Sub(at) > schedMissedGrace
}

// schedNotifyForDef 按定义可见性路由执行结果通知：公共任务发全体（fan-out），
// 私有任务只发创建者；创建者解析失败（无主/异常 user_id）只写日志，不发通知。
func schedNotifyForDef(def schedDef, class, head, body string) error {
	uid, err := schedUID(def.UserID)
	if err != nil || uid == 0 {
		schedWarn("sched_notify_no_owner", "schedule", def.ID, "user", def.UserID, "err", fmt.Sprint(err))
		return nil
	}
	if def.IsPublic {
		return notifyResult(class, head, body)
	}
	return notifyResultTo(class, head, body, []uint64{uid})
}

// schedDropMissed 丢弃一条错过的执行记录：不执行、不补跑。
//
// 周期定义：占位 task 置 done + sched-red 结果色 + 一条 sched-red 通知（不能
// 静默删任务），下一条由 schedEnsureNext 按相位补上。
// 一次性定义：占位 task 置 done + sched-red 结果色 + 一条 sched-red 通知，
// 再把定义置 enabled=0（与跑完收尾一致）。
func schedDropMissed(ex schedExec, def schedDef) {
	defer act.Catch(nil)
	taskID := ""
	if ex.TaskID.Valid {
		taskID = ex.TaskID.String
	}
	if def.RepeatType == schedRepeatOnce {
		schedFinishMissedOnce(ex, def, taskID)
	} else if taskID != "" && tasksStore != nil {
		// 置状态失败只告警：占位任务状态没改成 done 是瑕疵，但不该阻断 exec 清理（否则定义永久卡住）。
		if err := tasksStore.SetStatus(taskID, task.StatusDone, "定时任务已错过计划时间，本次未执行"); err != nil {
			schedWarn("sched_missed_status_set", "exec", ex.ID, "schedule", def.ID, "task", taskID, "err", err.Error())
		}
		if err := tasksStore.SetResultClass(taskID, task.ResultClassRed); err != nil {
			schedWarn("sched_missed_class", "exec", ex.ID, "schedule", def.ID, "task", taskID, "err", err.Error())
		}
		atText := time.Unix(ex.ScheduledAt, 0).In(time.Local).Format("2006-01-02 15:04")
		body := fmt.Sprintf("周期任务「%s」原计划于 %s 执行，但该时刻已过去超过 %s，本次未执行；下一条已按计划相位排期（task %s）。",
			def.Name, atText, schedMissedGrace, taskID)
		if err := schedNotifyForDef(def, task.ResultClassRed, "定时任务已错过："+def.Name, body); err != nil {
			schedWarn("sched_missed_notify", "exec", ex.ID, "err", err.Error())
		}
	}
	dbop.Exec(cf.DB(), `DELETE FROM schedule_exec WHERE id=? AND status='pending'`, ex.ID)
	chatlog("sched_missed", "exec", ex.ID, "schedule", def.ID, "scheduled_at", ex.ScheduledAt,
		"task", taskID, "repeat", def.RepeatType)
}

// schedFinishMissedOnce 一次性定义错过时的收尾：占位 task 置 done + 红结果色 + 通知 + 停用定义。
// 通知必须发出——「过期的提醒不跑」是用户可见的行为变化，不能只留一行日志。
func schedFinishMissedOnce(ex schedExec, def schedDef, taskID string) {
	if tasksStore != nil && taskID != "" {
		if err := tasksStore.SetStatus(taskID, task.StatusDone, "定时任务已错过计划时间，未执行"); err != nil {
			schedWarn("sched_missed_status_set", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
		if err := tasksStore.SetResultClass(taskID, task.ResultClassRed); err != nil {
			schedWarn("sched_missed_class", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
	}
	atText := time.Unix(ex.ScheduledAt, 0).In(time.Local).Format("2006-01-02 15:04")
	body := fmt.Sprintf("定时任务「%s」原计划于 %s 执行，但该时刻已过去超过 %s，本次未执行；该一次性定义已停用（task %s）。如需再次执行请重新设置计划时间。",
		def.Name, atText, schedMissedGrace, taskID)
	if err := schedNotifyForDef(def, task.ResultClassRed, "定时任务已错过："+def.Name, body); err != nil {
		schedWarn("sched_missed_notify", "exec", ex.ID, "err", err.Error())
	}
	schedPauseDef(def.ID)
}

// schedPendingExecs 取所有待执行记录（JOIN 定义、要求启用），到期与否在 Go 侧判定。
func schedPendingExecs() []schedExec {
	recs := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT e.id,e.schedule_id,e.scheduled_at,e.task_id,e.session_id,e.status
		FROM schedule_exec e JOIN scheduled_tasks t ON t.id=e.schedule_id
		WHERE e.status='pending' AND t.enabled=1
		ORDER BY e.scheduled_at`))
	execs := make([]schedExec, 0, len(recs))
	for _, r := range recs {
		execs = append(execs, schedExecFrom(r))
	}
	return execs
}

// schedClaimExec 原子认领：把 pending 改成 running 的那一轮拥有这条记录。
func schedClaimExec(id int64) bool {
	res := dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running', updated=? WHERE id=? AND status='pending'`, time.Now().Unix(), id)
	return dbop.RowsAffected(res) == 1
}

// schedPrefetchNext 认领成功后同步预生成下一条 pending exec：相位锚 = 本次
// scheduled_at（执行耗时不把闹钟越拖越晚），锚推出的时刻已不晚于当前时刻
// （执行时长跨过周期）则退化为从 now 重算。once 不生成下一条；已有 pending
// （保存/启用时刚重排过）不重复插。下一条的预创建任务在此一并立项。
func schedPrefetchNext(ex schedExec, def schedDef) {
	defer act.Catch(nil)
	if def.RepeatType == schedRepeatOnce {
		return
	}
	now := time.Now().UTC()
	prev := time.Unix(ex.ScheduledAt, 0)
	at, ok := nextPlannedAt(def, prev)
	if ok && !at.After(now) {
		at, ok = nextPlannedAt(def, now)
	}
	if !ok {
		// 规则非法：不猜默认值、不插永不触发的 pending，只告警（定义保持启用，
		// 用户修好规则后由 schedEnsureNext 兜底补上）。
		schedWarn("sched_next_invalid", "exec", ex.ID, "schedule", def.ID, "repeat_type", def.RepeatType)
		return
	}
	if schedHasExecStatus(def.ID, "pending") {
		chatlog("sched_next_exists", "exec", ex.ID, "schedule", def.ID)
		return
	}
	id := schedInsertExec(def.ID, at)
	if id <= 0 {
		schedWarn("sched_next_insert_fail", "exec", ex.ID, "schedule", def.ID, "at", at.Format(time.RFC3339))
		return
	}
	schedCreatePendingTask(def.ID, id, def, at)
	chatlog("sched_next_prefetch", "exec", ex.ID, "schedule", def.ID, "next", id, "at", at.Format(time.RFC3339))
}

// schedHasExecStatus 判断某个定义名下是否存在指定状态的执行记录。
func schedHasExecStatus(schedID, status string) bool {
	rec := dbop.QueryRow(cf.DB(),
		`SELECT 1 AS hit FROM schedule_exec WHERE schedule_id=? AND status=? LIMIT 1`, schedID, status)
	return rec != nil && rec["hit"] != nil
}

// schedHasRunning 判断某个定义是否已有执行记录在跑（running）。
// 周期叠加（执行时长跨过下一个周期）时用它避免同定义并发执行两个会话。
func schedHasRunning(schedID string) bool {
	return schedHasExecStatus(schedID, "running")
}

// schedDropSkipped 丢弃一条因「同定义已有 running」而被跳过的执行记录：
// 删掉这条 pending exec 及其预创建 planning 任务，只留日志（不引入 skipped 状态、
// 不改 CHECK 约束）；下一条由 schedEnsureNext 按相位补上。
func schedDropSkipped(ex schedExec) {
	defer act.Catch(nil)
	taskID := ""
	if ex.TaskID.Valid {
		taskID = ex.TaskID.String
	}
	if taskID != "" && tasksStore != nil {
		// 删除失败只告警：占位任务留在清单里是瑕疵，但不该阻断 exec 清理。
		if err := tasksStore.DeleteScheduledTask(taskID); err != nil {
			schedWarn("sched_skip_task_del_fail", "exec", ex.ID, "schedule", ex.ScheduleID,
				"task", taskID, "err", err.Error())
		}
	}
	dbop.Exec(cf.DB(), `DELETE FROM schedule_exec WHERE id=? AND status='pending'`, ex.ID)
	chatlog("sched_skip_busy", "exec", ex.ID, "schedule", ex.ScheduleID,
		"scheduled_at", ex.ScheduledAt, "task", taskID)
}

// schedEnsureNext 兜底排期：保证每个 enabled 定义始终有且仅有一条 pending 执行记录。
//
// pending 会因进程重启、异常删除或历史缺口而丢失；丢了之后没有任何代码路径会再排期，
// 周期定义就静默永不再触发。这里每轮扫一遍 enabled 定义，缺什么补什么：
//   - 已有 pending：跳过（幂等，多轮重复执行不会产生第二条 pending）
//   - 已有 running 且无 pending：按 nextPlannedAt(def, now) 补一条（认领时预生成
//     保证 running 期间必有 pending，这里只兜异常缺失的底）
//   - 周期定义两者皆无：按 nextPlannedAt(def, now) 补一条 pending + 预创建 planning 任务
//   - 规则文本非法：不猜默认值，只告警（避免插入一条永不触发的 pending）
//   - once：见 schedEnsureOnce
func schedEnsureNext() {
	defer act.Catch(nil)
	now := time.Now().UTC()
	for _, r := range dbop.FetchRows(dbop.Query(cf.DB(), `SELECT id FROM scheduled_tasks WHERE enabled=1`)) {
		id := r.Str("id")
		if schedHasExecStatus(id, "pending") {
			continue
		}
		def, err := schedLoadDef(id)
		if err != nil {
			schedWarn("sched_ensure_def_fail", "schedule", id, "err", err.Error())
			continue
		}
		if def.RepeatType == schedRepeatOnce {
			schedEnsureOnce(def, now)
			continue
		}
		at, ok := nextPlannedAt(def, now)
		if !ok {
			schedWarn("sched_next_invalid", "schedule", id, "repeat", def.RepeatType)
			continue
		}
		execID := schedInsertExec(id, at)
		if execID <= 0 {
			schedWarn("sched_ensure_insert_fail", "schedule", id)
			continue
		}
		schedCreatePendingTask(id, execID, def, at)
		chatlog("sched_ensure_next", "schedule", id, "exec", execID, "at", at.Format(time.RFC3339))
	}
}

// schedEnsureOnce 兜底处理一次性定义（没有 pending 也没有 running 时才会走到）：
// 已触发过或 once_at 已过都只关停定义、保留行（与 schedFinishExec / schedFinishMissedOnce
// 的收尾一致，不重排、不删除）；once_at 仍在未来则补一条 pending——保存时排上的那条
// 若丢了，这是唯一的补救路径。
func schedEnsureOnce(def schedDef, now time.Time) {
	if schedFired(def.ID) {
		schedPauseDef(def.ID)
		chatlog("sched_once_fired_pause", "schedule", def.ID)
		return
	}
	if !def.OnceAt.Valid {
		schedWarn("sched_next_invalid", "schedule", def.ID, "repeat", def.RepeatType)
		return
	}
	at := time.Unix(def.OnceAt.Int64, 0)
	if !at.After(now) {
		schedPauseDef(def.ID)
		chatlog("sched_once_expired", "schedule", def.ID, "once_at", def.OnceAt.Int64)
		return
	}
	execID := schedInsertExec(def.ID, at)
	if execID <= 0 {
		schedWarn("sched_ensure_insert_fail", "schedule", def.ID)
		return
	}
	schedCreatePendingTask(def.ID, execID, def, at)
	chatlog("sched_ensure_next", "schedule", def.ID, "exec", execID, "at", at.Format(time.RFC3339))
}

// schedLoadDef 按定义 ID 读取调度所需字段；定义不存在（已被删除）返回错误。
func schedLoadDef(id string) (schedDef, error) {
	rec := dbop.QueryRow(cf.DB(), `SELECT id,user_id,name,prompt,model_id,model_params,
		timeout_minutes,repeat_type,repeat_every,time_of_day,once_at,enabled,is_public
		FROM scheduled_tasks WHERE id=?`, id)
	if rec["id"] == nil {
		return schedDef{}, fmt.Errorf("定时任务定义不存在: %s", id)
	}
	return schedDef{
		ID:             rec.Str("id"),
		UserID:         rec.Str("user_id"),
		Name:           rec.Str("name"),
		Prompt:         rec.Str("prompt"),
		ModelID:        int64(rec.Int("model_id")),
		ModelParams:    rec.Str("model_params"),
		TimeoutMinutes: int(rec.Int("timeout_minutes")),
		RepeatType:     rec.Str("repeat_type"),
		RepeatEvery:    rec.NStr("repeat_every"),
		TimeOfDay:      rec.NStr("time_of_day"),
		OnceAt:         rec.NInt("once_at"),
		Enabled:        int(rec.Int("enabled")),
		IsPublic:       rec.Int("is_public") == 1,
	}, nil
}

// schedLoadExec 按记录 ID 读回一条执行记录（认领后取最新 task_id/session_id 用）。
func schedLoadExec(id int64) (schedExec, error) {
	recs := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT id,schedule_id,scheduled_at,task_id,session_id,status
		FROM schedule_exec WHERE id=?`, id))
	if len(recs) == 0 {
		return schedExec{}, fmt.Errorf("执行记录不存在: %d", id)
	}
	return schedExecFrom(recs[0]), nil
}

func schedExecFrom(r dbop.Record) schedExec {
	return schedExec{
		ID:          r.Int("id"),
		ScheduleID:  r.Str("schedule_id"),
		ScheduledAt: r.Int("scheduled_at"),
		TaskID:      r.NStr("task_id"),
		SessionID:   r.NStr("session_id"),
		Status:      r.Str("status"),
	}
}

// schedRun 一次执行的完整链路：prepare（补建 task → 建立执行会话 → 选模型）→
// run（跑一个无人值守回合）→ 回写。prepare 任何一步失败由入口 defer 统一收尾
// （schedPrepareFail：直接判失败 + 红通知，不走重试）；回合跑完仍未终态时不判
// 失败，执行记录留在 running，交由自愈接手。
func schedRun(ex schedExec, def schedDef) {
	defer act.Catch(nil)
	var taskID, sid, failStep, failReason string
	defer func() {
		if failStep != "" {
			schedPrepareFail(ex, def, taskID, sid, failStep, failReason)
		}
	}()
	taskID, err := schedEnsureTask(ex, def)
	if err != nil {
		schedWarn("sched_task_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		failStep, failReason = "建任务", err.Error()
		return
	}
	var uid uint64
	uid, sid, err = schedEnsureSession(ex, def)
	if err != nil {
		schedWarn("sched_session_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		failStep, failReason = "建会话", err.Error()
		return
	}
	// 会话一旦建好就立刻回写 task_id/session_id：同一轮扫描紧接着跑自愈，缺会话时它只能
	// 靠执行记录心跳判定现场；先回写可压短该窗口，失败路径也留下可定位的会话。
	schedMarkExec(ex.ID, taskID, sid)
	vendor, model, err := schedPickModel(uid, def)
	if err != nil {
		schedWarn("sched_model_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		failStep, failReason = "选模型", err.Error()
		return
	}
	chatlog("sched_run", "exec", ex.ID, "schedule", def.ID, "uid", uid, "sid", sid, "task", taskID, "model", model)
	schedRunTurn(uid, sid, schedFirstPrompt(def, taskID), vendor, model, schedSel(def))
	schedFinishExec(ex, def, taskID, sid)
}

// 重复类型取值（scheduled_tasks.sql 的 CHECK 枚举）。周期类型共用一套排期规则，见 nextPlannedAt。
const (
	schedRepeatOnce    = "once"
	schedRepeatHourly  = "hourly"
	schedRepeatDaily   = "daily"
	schedRepeatWeekly  = "weekly"
	schedRepeatMonthly = "monthly"
)

// schedMonthlyLookahead 是 monthly 排期向后看的月数。理论上当月 + 次月已足够（次月任何
// 候选日必然晚于 after），多看一个月只为在规则文本被改坏（如 CSV 全是 31 而连续小月）时
// 仍有确定结果，取 3 兼顾「不无限循环」与「覆盖连续小月」。
const schedMonthlyLookahead = 3

// schedEnsureTask 确定本次执行要推进的 task：执行记录里已记下 task_id 视为同一
// 次执行的自愈续跑——任务仍是 planning 态则推入 running 后沿用，否则原样沿用
// （绝不跨执行复用）；没有 task_id 时兜底立项（正常链路下保存/上轮收尾已预创建）。
// running，步骤列表保持为空由执行会话自规划。description 由定义在创建时一次写入，这里只推状态。
func schedEnsureTask(ex schedExec, def schedDef) (_ string, err error) {
	defer act.Catch(&err)
	if tasksStore == nil {
		return "", fmt.Errorf("tasks.db 未初始化")
	}
	if ex.TaskID.Valid && ex.TaskID.String != "" {
		id := ex.TaskID.String
		if st, _, e := tasksStore.StatusOf(id); e == nil && st == task.StatusPlanning {
			act.Assert(tasksStore.StartScheduledTask(id))
		}
		return id, nil
	}
	id := act.Ensure(tasksStore.CreateScheduledTask(def.ID, schedTaskTitle(def, time.Time{}), strings.TrimSpace(def.Prompt), schedDefaultConstraints)).Get[string](0)
	act.Assert(tasksStore.StartScheduledTask(id))
	return id, nil
}

// schedTaskTitle 预创建/兜底立项时的任务标题：定义名为主体，at 为该条 exec 的
// 计划触发时刻（零值时退回 nextPlannedAt 现算），写的是「下次执行时间」，让人一眼
// 看到下一轮何时跑。各次执行的标题相同或相近，差异只体现在这一段。
func schedTaskTitle(def schedDef, at time.Time) string {
	title := def.Name
	if at.IsZero() {
		at, _ = nextPlannedAt(def, time.Now().UTC())
	}
	if !at.IsZero() {
		title += " · 下次 " + at.In(time.Local).Format("2006-01-02 15:04")
	}
	return title
}

// schedEnsureSession 确定本次执行的会话：执行记录已记下会话就沿用（自愈续跑同一会话），
// 否则按闹钟名建一条 origin='scheduled' 的新会话。返回归属 uid 与会话 ID。
func schedEnsureSession(ex schedExec, def schedDef) (uint64, string, error) {
	uid, err := schedUID(def.UserID)
	if err != nil {
		return 0, "", err
	}
	if ex.SessionID.Valid && ex.SessionID.String != "" {
		sid := ex.SessionID.String
		if sessionOrigin(sid) == sessionOriginScheduled && sessionOwned(uid, sid) {
			return uid, sid, nil
		}
	}
	sid, err := schedNewSession(uid, def.Name)
	if err != nil {
		return 0, "", err
	}
	chatlog("sched_session", "exec", ex.ID, "schedule", def.ID, "sid", sid)
	return uid, sid, nil
}

// schedFinishExec 回合结束后回写：task 已终态才把执行记录置 done；once 定义置
// enabled=0。未终态则留 running 等自愈（不判失败）。下一条 pending 不在这里排——
// 认领成功时已由 schedPrefetchNext 预生成（相位锚 = 本次 scheduled_at，错过不补、
// 忙则跳过、自愈上限 2 次的口径不变）。
func schedFinishExec(ex schedExec, def schedDef, taskID, sid string) {
	if tasksStore == nil {
		return
	}
	status, class, err := tasksStore.StatusOf(taskID)
	if err != nil {
		schedWarn("sched_status_fail", "exec", ex.ID, "task", taskID, "err", err.Error())
		return
	}
	if status != task.StatusDone && status != task.StatusAbandoned {
		chatlog("sched_run_unfinished", "exec", ex.ID, "task", taskID, "status", status, "result_class", class)
		return
	}
	schedExecDone(ex.ID, taskID, sid)
	chatlog("sched_exec_done", "exec", ex.ID, "task", taskID, "status", status, "result_class", class)
	if def.RepeatType == schedRepeatOnce {
		schedPauseDef(def.ID)
	}
}

// nextPlannedAt 算下一次计划触发时刻（UTC）：**严格晚于 after 的最近一个规则命中时刻**。
// once 没有下一次（零值 + false）。
//
// after 由调用方决定，也就决定了相位：传「上一次 scheduled_at」即按相位推进（daily 09:00
// 永远是 09:00），传 now 即从当前时刻重算。相位不锚在「上一次执行完成时刻」——执行耗时
// 不该把闹钟越拖越晚。
//
// 规则语义出自 assets/schema/serve/scheduled_tasks.sql 的 repeat_every / time_of_day 注释：
//   - hourly : repeat_every 为 'N'（1..24），每 N 小时
//   - daily  : time_of_day 'HH:MM'（本地时区），每天一次
//   - weekly : repeat_every 为星期 CSV，1=周一 … 7=周日
//   - monthly: repeat_every 为日期 CSV 1..31；选中日期当月不存在时取当月最后一天
//
// 规则文本非法（空/非数字/越界）一律返回 false，不 panic、不猜默认值——调用方据此告警，
// 避免一条静默永不触发的 pending。本函数是纯函数（只依赖入参与 time.Local），便于单测。
func nextPlannedAt(def schedDef, after time.Time) (time.Time, bool) {
	switch def.RepeatType {
	case schedRepeatHourly:
		n, ok := schedParseHourlyEvery(def.RepeatEvery)
		if !ok {
			return time.Time{}, false
		}
		// hourly 无对齐整点的语义（首相位 = 保存/启用时刻 + N 小时），直接顺推即可。
		return after.Add(time.Duration(n) * time.Hour).UTC(), true
	case schedRepeatDaily:
		h, m, ok := schedParseTimeOfDay(def.TimeOfDay)
		if !ok {
			return time.Time{}, false
		}
		al := after.In(time.Local)
		at := time.Date(al.Year(), al.Month(), al.Day(), h, m, 0, 0, time.Local)
		if !at.After(after) { // 今天这个点已经过了（含恰好相等），顺延到明天同一时刻
			at = at.AddDate(0, 0, 1)
		}
		return at.UTC(), true
	case schedRepeatWeekly:
		days, ok := schedParseDayCSV(def.RepeatEvery, 1, 7)
		if !ok {
			return time.Time{}, false
		}
		h, m, ok := schedParseTimeOfDay(def.TimeOfDay)
		if !ok {
			return time.Time{}, false
		}
		// 从 after 当天起逐日找，最多 8 天（含当天与下周同一星期）必然命中，
		// 因为 CSV 至少有一个星期值。
		al := after.In(time.Local)
		for i := 0; i <= 7; i++ {
			d := al.AddDate(0, 0, i)
			if !days[schedISOWeekday(d.Weekday())] {
				continue
			}
			at := time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, time.Local)
			if at.After(after) {
				return at.UTC(), true
			}
		}
		return time.Time{}, false
	case schedRepeatMonthly:
		days, ok := schedParseDayCSV(def.RepeatEvery, 1, 31)
		if !ok {
			return time.Time{}, false
		}
		h, m, ok := schedParseTimeOfDay(def.TimeOfDay)
		if !ok {
			return time.Time{}, false
		}
		// 逐月收集候选，取严格晚于 after 的最小者。候选日超过当月天数时落到月末
		// （31 号在 2 月 → 28/29 号），与 schema 注释一致。
		al := after.In(time.Local)
		var best time.Time
		for i := range schedMonthlyLookahead {
			y, mo := al.Year(), int(al.Month())+i // time.Date 自动归一溢出月份
			last := schedLastDayOfMonth(y, mo)
			for d := range days {
				day := min(d, last)
				at := time.Date(y, time.Month(mo), day, h, m, 0, 0, time.Local)
				if !at.After(after) {
					continue
				}
				if best.IsZero() || at.Before(best) {
					best = at
				}
			}
		}
		if best.IsZero() {
			return time.Time{}, false
		}
		return best.UTC(), true
	}
	// once 与未知类型：没有下一次。
	return time.Time{}, false
}

// schedParseHourlyEvery 解析 hourly 的 repeat_every：单个 1..24 整数。
func schedParseHourlyEvery(v sql.NullString) (int, bool) {
	if !v.Valid {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(v.String))
	if err != nil || n < 1 || n > 24 {
		return 0, false
	}
	return n, true
}

// schedParseTimeOfDay 解析 'HH:MM'（本地时区的墙上时间）。
func schedParseTimeOfDay(v sql.NullString) (int, int, bool) {
	if !v.Valid {
		return 0, 0, false
	}
	t, err := time.Parse("15:04", strings.TrimSpace(v.String))
	if err != nil {
		return 0, 0, false
	}
	return t.Hour(), t.Minute(), true
}

// schedParseDayCSV 解析逗号分隔的整数集合（weekly 的星期 / monthly 的日期），要求全部落在
// [lo,hi]。返回集合形式便于 weekly/monthly 直接查表。空集合视为非法规则。
func schedParseDayCSV(v sql.NullString, lo, hi int) (map[int]bool, bool) {
	if !v.Valid {
		return nil, false
	}
	out := map[int]bool{}
	for p := range strings.SplitSeq(strings.TrimSpace(v.String), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, err := strconv.Atoi(p)
		if err != nil || n < lo || n > hi {
			return nil, false
		}
		out[n] = true
	}
	return out, len(out) > 0
}

// schedISOWeekday 把 Go 的 Weekday（周日=0）映射成 schema 的 1=周一 … 7=周日。
func schedISOWeekday(wd time.Weekday) int {
	if wd == time.Sunday {
		return 7
	}
	return int(wd)
}

// schedLastDayOfMonth 返回 y 年 mo 月（可溢出，time.Date 自动归一）的天数。
// 用 UTC 构造以免夏令时切换把「当月最后一天」算偏一天。
func schedLastDayOfMonth(y, mo int) int {
	return time.Date(y, time.Month(mo)+1, 0, 12, 0, 0, 0, time.UTC).Day()
}

// schedInsertExec 插入一条待执行记录（预生成下一条），返回新行 id（0=失败）。
// scheduled_at 存 unix 秒（UTC）。
func schedInsertExec(schedID string, at time.Time) int64 {
	res := dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id,scheduled_at,task_id,session_id,status) VALUES (?1,?2,'','','pending')`,
		schedID, at.UTC().Unix())
	return dbop.LastInsertId(res)
}

// schedCreatePendingTask 为一条 pending exec 立项 planning 态的真实任务并回写
// task_id：保存定义与每轮执行完毕预生成下一条时各调一次。失败仅告警不中断——
// exec 缺 task_id 时调度器触发仍会兜底立项（schedEnsureTask）。
func schedCreatePendingTask(schedID string, execID int64, def schedDef, at time.Time) {
	if tasksStore == nil || execID <= 0 {
		return
	}
	id, err := tasksStore.CreateScheduledTask(def.ID, schedTaskTitle(def, at), strings.TrimSpace(def.Prompt), schedDefaultConstraints)
	if err != nil {
		schedWarn("sched_precreate_fail", "exec", execID, "schedule", def.ID, "err", err.Error())
		return
	}
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET task_id=?, updated=? WHERE id=?`, id, time.Now().Unix(), execID)
	chatlog("sched_precreate", "exec", execID, "schedule", def.ID, "task", id)
}

// schedDeletePendingExecs 清掉该定义尚未触发的执行记录：保存/编辑/停用定义时先清
// 后插（或不再插），保证任意时刻每个定义至多一条 pending。pending exec 上已预创建
// 的 planning 任务一并物理删除（DeleteScheduledTask 只删 planning，running/done 不动）；
// 删除失败仅告警，不阻断 exec 清理。
func schedDeletePendingExecs(schedID string) {
	if tasksStore != nil {
		rows := dbop.Query(cf.DB(),
			`SELECT task_id FROM schedule_exec WHERE schedule_id=? AND status='pending' AND task_id<>''`, schedID)
		dbop.FetchRow(rows, func(r dbop.Record) bool {
			if err := tasksStore.DeleteScheduledTask(r.Str("task_id")); err != nil {
				schedWarn("sched_pending_task_del_fail", "schedule", schedID, "task", r.Str("task_id"), "err", err.Error())
			}
			return true
		})
	}
	dbop.Exec(cf.DB(), `DELETE FROM schedule_exec WHERE schedule_id=? AND status='pending'`, schedID)
}

// schedPlanFirstFire 算定义保存/启用后的首个计划触发时刻：once 取 once_at；
// 周期类型交给 nextPlannedAt（hourly/daily/weekly/monthly）——以当前时刻为锚算
// 严格晚于它的最近命中；规则非法（解析失败）时返回 false，不预生成任何 pending。
func schedPlanFirstFire(def schedDef) (time.Time, bool) {
	if def.RepeatType == schedRepeatOnce {
		if !def.OnceAt.Valid {
			return time.Time{}, false
		}
		return time.Unix(def.OnceAt.Int64, 0), true
	}
	return nextPlannedAt(def, time.Now().UTC())
}

// schedFired 判断该定义是否已触发过：存在非 pending 的执行记录即算。
// 一次性定义跑完即不可再编辑（没有下一次可改）。
func schedFired(schedID string) bool {
	recs := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT id FROM schedule_exec WHERE schedule_id=? AND status<>'pending' LIMIT 1`, schedID))
	return len(recs) > 0
}

// schedRecoverMax 是自愈上限：用尽后不再推回合，按失败结束（done + 红结果色）。
const schedRecoverMax = 2

// 等旧回合退出的有界等待：每 200ms 查一次 IsActive，超时放弃本轮、下轮重试。
const (
	schedCancelWait = 5 * time.Second
	schedCancelPoll = 200 * time.Millisecond
)

// schedAction 是自愈判定的结论。
type schedAction int

const (
	schedStay   schedAction = iota // 未到阈值：回合可能还在跑，本轮不动作
	schedPush                      // 到阈值且还有自愈额度：推一个恢复回合
	schedGiveUp                    // 到阈值且额度用尽：按失败结束（done + 红通知）
)

// schedShouldRecover 判定该不该动这条运行中的记录。首次给 timeout_minutes，
// 已自愈过的翻倍（给恢复回合留出跑的时间）；idle 是会话距上次心跳的时长。
func schedShouldRecover(idle, timeout time.Duration, n int) schedAction {
	threshold := timeout
	if n >= 1 {
		threshold = timeout * 2
	}
	if idle <= threshold {
		return schedStay
	}
	if n >= schedRecoverMax {
		return schedGiveUp
	}
	return schedPush
}

// schedTimeout 取定义的超时阈值；未设置或非法按 5 分钟（与 schema 默认值一致）。
func schedTimeout(def schedDef) time.Duration {
	if def.TimeoutMinutes <= 0 {
		return 5 * time.Minute
	}
	return time.Duration(def.TimeoutMinutes) * time.Minute
}

// schedRecover 扫一遍运行中的执行记录：已终态收敛、超时推一把、额度用尽按失败结束。
func schedRecover() {
	defer act.Catch(nil)
	for _, ex := range schedRunningExecs() {
		schedRecoverExec(ex)
	}
}

// schedRunningExecs 取所有运行中的执行记录。
func schedRunningExecs() []schedExec {
	recs := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT id,schedule_id,scheduled_at,task_id,session_id,status
		FROM schedule_exec WHERE status='running' ORDER BY id`))
	execs := make([]schedExec, 0, len(recs))
	for _, r := range recs {
		execs = append(execs, schedExecFrom(r))
	}
	return execs
}

// schedRecoverExec 单条运行中记录的自愈判定。是否结束只看 task 是否终态，
// 是否卡死只看会话心跳，调度器绝不直接判失败。
func schedRecoverExec(ex schedExec) {
	if tasksStore == nil {
		return
	}
	def, err := schedLoadDef(ex.ScheduleID)
	if err != nil {
		// 定义已删：闹钟降级为纯触发器，不弃权也不强行续跑，按任务状态收敛。
		schedRecoverNoDef(ex, err)
		return
	}
	taskID := schedRecoverTaskID(ex)
	if taskID != "" {
		status, class, err := tasksStore.StatusOf(taskID)
		if err != nil {
			schedWarn("sched_recover_status", "exec", ex.ID, "task", taskID, "err", err.Error())
			return
		}
		if status == task.StatusDone || status == task.StatusAbandoned {
			schedFinishExec(ex, def, taskID, ex.SessionID.String)
			chatlog("sched_recover_closed", "exec", ex.ID, "task", taskID, "status", status, "result_class", class)
			return
		}
	}
	uid, err := schedUID(def.UserID)
	if err != nil {
		// 归属用户已不存在：既不能恢复也无法通知，只能收尾。
		schedWarn("sched_recover_no_user", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		schedExecDone(ex.ID, taskID, ex.SessionID.String)
		return
	}
	sid := ex.SessionID.String
	if sid == "" {
		// 执行记录还没记下会话：可能刚认领、正在立项建会话（同一轮扫描会立刻再扫到它），
		// 也可能进程重启后现场已丢。以记录自身的 updated 作心跳锚点：初始化窗口内不动，
		// 超过一个超时阈值才判定现场丢失、直接起新回合。
		idle, err := schedExecIdleSince(ex.ID)
		if err != nil {
			schedWarn("sched_recover_exec_idle", "exec", ex.ID, "err", err.Error())
		} else if idle <= schedTimeout(def) {
			return
		}
		schedPushTurn(ex, def, taskID, 0)
		return
	}
	n := schedCountRecover(uid, sid)
	idle, err := schedIdleSince(sid)
	if err != nil {
		schedWarn("sched_recover_idle", "exec", ex.ID, "sid", sid, "err", err.Error())
		schedPushTurn(ex, def, taskID, n)
		return
	}
	switch schedShouldRecover(idle, schedTimeout(def), n) {
	case schedStay:
		return
	case schedGiveUp:
		schedGiveUpRecover(ex, def, taskID, sid, n)
		return
	}
	// 起新回合前必须让旧回合退出：还在跑就先 Cancel（等同用户点停止），
	// 等 IsActive 翻 false 再接管；等不到则本轮放弃，下一轮重试。
	if IsActive(sid) {
		Cancel(sid)
		if !schedAwaitIdle(sid) {
			chatlog("sched_recover_busy", "exec", ex.ID, "sid", sid, "n", n)
			return
		}
	}
	schedPushTurn(ex, def, taskID, n)
}

// schedRecoverNoDef 定义已删时的自愈：不弃权，按任务状态收敛。闹钟降级为纯触发器后，
// 定义没了就没有模型可依，不起新回合：
//   - 任务已终态 → 收尾执行记录（正在跑的那次正常结束）；
//   - 会话仍活跃或心跳未超时 → 不动，等 agent 自己收敛；
//   - 心跳超时仍不终态 → 判失败：task 置 done（失败也是 done，结果用红结果色 + 通知表达），
//     记录收尾（避免留下永久 running 的孤儿任务）。
//
// 认领后既无 task_id 也无会话的极端情形仍直接收尾。
func schedRecoverNoDef(ex schedExec, loadErr error) {
	sid := ex.SessionID.String
	taskID := ex.TaskID.String
	if taskID == "" && sid == "" {
		schedWarn("sched_recover_no_def", "exec", ex.ID, "schedule", ex.ScheduleID, "err", loadErr.Error())
		schedExecDone(ex.ID, "", "")
		return
	}
	if taskID != "" {
		status, _, err := tasksStore.StatusOf(taskID)
		if err != nil {
			// 任务库暂时不可读：不动，下轮重试。
			schedWarn("sched_recover_no_def_status", "exec", ex.ID, "task", taskID, "err", err.Error())
			return
		}
		if status == task.StatusDone || status == task.StatusAbandoned {
			schedExecDone(ex.ID, taskID, sid)
			chatlog("sched_recover_closed", "exec", ex.ID, "task", taskID, "status", status)
			return
		}
	}
	name := "定时任务"
	if sid != "" {
		if rec := dbop.QueryRow(cf.DB(), `SELECT title FROM sessions WHERE id=?`, sid); rec["title"] != nil {
			name = rec.Str("title")
		}
		if IsActive(sid) {
			return // 会话仍在跑，等 agent 自己收敛
		}
		if idle, err := schedIdleSince(sid); err == nil && idle <= schedTimeout(schedDef{}) {
			return // 心跳窗口内不动
		}
	} else if taskID != "" {
		// 无会话可看心跳：以执行记录回写时间为锚点，窗口内不动。
		if idle, err := schedExecIdleSince(ex.ID); err == nil && idle <= schedTimeout(schedDef{}) {
			return
		}
	}
	if taskID != "" {
		if err := tasksStore.SetStatus(taskID, task.StatusDone, "定时任务定义已删除，无法继续执行"); err != nil {
			schedWarn("sched_recover_no_def_status_set", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
		if err := tasksStore.SetResultClass(taskID, task.ResultClassRed); err != nil {
			schedWarn("sched_recover_no_def_class", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
	}
	// 定义已查不到（无主残留）：按约束静默，只写日志，不发通知。
	schedWarn("sched_recover_no_def_notify_silent", "exec", ex.ID, "task", taskID, "sid", sid,
		"head", "定时任务执行失败："+name, "detail", fmt.Sprintf("任务「%s」的定义已删除且无法恢复执行（task %s），已按失败结束。", name, taskID))
	chatlog("sched_recover_no_def_fail", "exec", ex.ID, "task", taskID, "sid", sid)
	schedExecDone(ex.ID, taskID, sid)
}

// schedRecoverTaskID 确定该记录要推进的 task：只认执行记录里记下的 task_id
// （同一次执行的自愈续跑）；没有就是没有，绝不跨执行复用该定义的历史任务。
func schedRecoverTaskID(ex schedExec) string {
	if ex.TaskID.Valid {
		return ex.TaskID.String
	}
	return ""
}

// schedPushTurn 在后台起一个恢复回合，不阻塞扫描循环。
func schedPushTurn(ex schedExec, def schedDef, taskID string, n int) {
	go schedResumeTurn(ex, def, taskID, n)
}

// schedResumeTurn 延续原会话推一个恢复回合：会话沿用执行记录里的 session_id，
// 老会话持有完整的执行现场，由当事人接着干，避免新上下文转述失真。prepare 任何
// 一步失败由入口 defer 统一收尾（schedPrepareFail：直接判失败 + 红通知，不走重试）。
func schedResumeTurn(ex schedExec, def schedDef, taskID string, n int) {
	defer act.Catch(nil)
	sid := ""
	failStep, failReason := "", ""
	defer func() {
		if failStep != "" {
			schedPrepareFail(ex, def, taskID, sid, failStep, failReason)
		}
	}()
	if taskID == "" {
		id, err := schedEnsureTask(ex, def)
		if err != nil {
			schedWarn("sched_recover_task_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
			failStep, failReason = "建任务", err.Error()
			return
		}
		taskID = id
	}
	var uid uint64
	uid, sid, err := schedEnsureSession(ex, def)
	if err != nil {
		schedWarn("sched_recover_session_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		failStep, failReason = "建会话", err.Error()
		return
	}
	vendor, model, err := schedPickModel(uid, def)
	if err != nil {
		schedWarn("sched_recover_model_fail", "exec", ex.ID, "schedule", def.ID, "err", err.Error())
		failStep, failReason = "选模型", err.Error()
		return
	}
	schedMarkExec(ex.ID, taskID, sid)
	chatlog("sched_recover_run", "exec", ex.ID, "schedule", def.ID, "sid", sid, "task", taskID, "attempt", n+1)
	schedRunTurn(uid, sid, schedRecoverPrompt(taskID, n), vendor, model, schedSel(def))
}

// schedAwaitIdle 有界等待会话不再活跃（旧回合已退出）；等不到返回 false。
func schedAwaitIdle(sid string) bool {
	deadline := time.Now().Add(schedCancelWait)
	for time.Now().Before(deadline) {
		if !IsActive(sid) {
			return true
		}
		time.Sleep(schedCancelPoll)
	}
	return !IsActive(sid)
}

// schedGiveUpRecover 自愈额度用尽：task 置 done（失败也是 done），结果色记红
// （前端菱形与通知同源），发一条红通知，执行记录收尾。
func schedGiveUpRecover(ex schedExec, def schedDef, taskID, sid string, n int) {
	reason := "自愈耗尽，按失败结束"
	if taskID != "" {
		if err := tasksStore.SetStatus(taskID, task.StatusDone, reason); err != nil {
			schedWarn("sched_giveup_status", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
		if err := tasksStore.SetResultClass(taskID, task.ResultClassRed); err != nil {
			schedWarn("sched_giveup_class", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
	}
	if err := schedNotifyForDef(def, task.ResultClassRed, "定时任务执行失败："+def.Name,
		fmt.Sprintf("任务「%s」经 %d 次自愈仍未结束（task %s，会话 %s），已按失败结束。", def.Name, n, taskID, sid)); err != nil {
		schedWarn("sched_notify_fail", "exec", ex.ID, "err", err.Error())
	}
	chatlog("sched_recover_giveup", "exec", ex.ID, "task", taskID, "sid", sid, "n", n)
	schedExecDone(ex.ID, taskID, sid)
	if def.RepeatType == schedRepeatOnce {
		schedPauseDef(def.ID)
	}
}

// schedPrepareFail 是 prepare 阶段失败的统一出口（schedRun / schedResumeTurn 入口
// defer 调用）：直接判失败、不走重试——task 置 done（失败也是 done，结果用红结果色
// 表达），调度器自己发红通知（写明失败步骤与原因，便于用户直接修配置），执行记录收尾。
// taskID 为空（任务单都没建成）时只能发通知 + 执行记录收尾。
func schedPrepareFail(ex schedExec, def schedDef, taskID, sid, step, reason string) {
	if taskID != "" {
		if err := tasksStore.SetStatus(taskID, task.StatusDone, "准备阶段失败："+step+"："+reason); err != nil {
			schedWarn("sched_prepare_status", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
		if err := tasksStore.SetResultClass(taskID, task.ResultClassRed); err != nil {
			schedWarn("sched_prepare_class", "exec", ex.ID, "task", taskID, "err", err.Error())
		}
	}
	if err := schedNotifyForDef(def, task.ResultClassRed, "定时任务执行失败："+def.Name,
		fmt.Sprintf("任务「%s」准备阶段失败（%s：%s），已按失败结束，未开始执行。", def.Name, step, reason)); err != nil {
		schedWarn("sched_prepare_notify", "exec", ex.ID, "err", err.Error())
	}
	chatlog("sched_prepare_fail", "exec", ex.ID, "schedule", def.ID, "task", taskID, "step", step, "err", reason)
	schedExecDone(ex.ID, taskID, sid)
	if def.RepeatType == schedRepeatOnce {
		schedPauseDef(def.ID)
	}
}
