package serve

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// 定时任务定义 CRUD。所有查询/写入均按当前登录用户（uid）隔离；
// 保存（新建/编辑）联动执行记录与占位任务：重建该定义唯一一条 pending，并立项 planning 状态的 task。

const (
	schedNameMaxLen   = 200
	schedTimeoutMax   = 1440 // 超时上限（分钟）
	schedPromptMaxLen = 10000
)

// schedDefaultConstraints 是无人值守约束的代码常量默认模板（静态文字，
// 不含 task_id 占位符——LLM 经 task_next_step 重定向后系统注入的任务全景已有 ID）。
// 定时任务约束不再作为 scheduled_tasks 的列存储：触发创建任务时直接注入本常量，
// 运行期不改写。
const schedDefaultConstraints = `本次执行由定时任务自动触发，用户不在场，执行期间无人应答。

- 禁止提问：需要确认、选择或授权的地方，按你判断的推荐方案直接执行，不向用户提问、不等待确认。
- 不要创建新的任务（不要另行 task_new，本任务不绑定项目目录，文件与沙箱工具照常可用），应该用 task_plan 为本任务规划步骤，然后自动推进。
- 必须推进到终态：任务结束后必须调用 task_update 将状态设置为 done，无论实际工作是否完成。如果任务失败，在 status_reason 写清失败原因、已尝试什么（定时任务没有 onhold/abandoned，成败一律用 done 表达，结果靠通知与结果色区分）。
- 最后一步固定：置终态之前调用 send_notification 发送执行结果通知——正常成功用 class=sched-green，成功但结果含需留意的问题用 sched-yellow，失败或需立即关注用 sched-red。注意：用户需求（描述）可能要求仅在失败时发送通知（成功则不发），应遵照描述执行。`

// schedInput 是新建/编辑共用的表单字段（JSON body）。
type schedInput struct {
	Name           string  `json:"name"`
	Prompt         string  `json:"prompt"`
	ModelID        int64   `json:"model_id"`     // 创建时固化的模型（models.id，隐含供应商）；必须 > 0 且可用
	ModelParams    string  `json:"model_params"` // 参数覆盖 JSON（{"temperature":..,"reasoning":..}）；'' = 全跟随全局默认
	TimeoutMinutes int     `json:"timeout_minutes"`
	RepeatType     string  `json:"repeat_type"`
	RepeatEvery    string  `json:"repeat_every"` // CSV：hourly 'N'；weekly '1,3'；monthly '1,15'
	TimeOfDay      string  `json:"time_of_day"`  // 'HH:MM'，daily/weekly/monthly 用
	OnceAt         *string `json:"once_at"`      // 本地时区输入（RFC3339 或 'YYYY-MM-DD HH:MM'），存储转 unix 秒（UTC）
	IsPublic       bool    `json:"is_public"`    // 公共任务：所有人可见、完成通知发全体；默认私有仅创建者可见
	// 保存后立即执行一次：一次性标志，不落库，仅对本次保存生效。
	RunImmediately bool `json:"run_immediately"`
}

// validateSchedInput 校验表单字段；返回规整后的 repeat_every / time_of_day / once_at（unix 秒 UTC，非 once 为 NULL）。
// model_id 强校验：必须 > 0、模型存在且启用、供应商启用且归属在当前用户可见范围
// （与 GetModelByName 同一条件），不合法一律 400——靠数据模型消掉残缺配置，不靠事后兼容。
func validateSchedInput(in *schedInput, uid uint64) (repeatEvery, timeOfDay string, onceAt sql.NullInt64, err error) {
	in.Name = strings.TrimSpace(in.Name)
	in.Prompt = strings.TrimSpace(in.Prompt)
	if in.ModelID <= 0 {
		return "", "", sql.NullInt64{}, fmt.Errorf("模型 ID 必填")
	}
	mrec := dbop.QueryRow(cf.DB(), `SELECT m.id FROM models m JOIN vendors v ON v.id = m.vendor_id
		WHERE m.id = ? AND m.is_active = 1 AND v.is_active = 1 AND v.owner_uid IN (0, ?)`,
		in.ModelID, uid)
	if mrec["id"] == nil {
		return "", "", sql.NullInt64{}, fmt.Errorf("模型不存在或不可用: %d", in.ModelID)
	}
	if in.Name == "" || len([]rune(in.Name)) > schedNameMaxLen {
		return "", "", sql.NullInt64{}, fmt.Errorf("名称必填且不超过 %d 字", schedNameMaxLen)
	}
	// model_params：空串合法（= 全跟随全局默认）；非空必须是合法 JSON，非法 400 拒绝，
	// 不静默清空、不改写——落库存原文。
	in.ModelParams = strings.TrimSpace(in.ModelParams)
	if in.ModelParams != "" {
		var v any
		if err := json.Unmarshal([]byte(in.ModelParams), &v); err != nil {
			return "", "", sql.NullInt64{}, fmt.Errorf("model_params 必须是合法 JSON 或留空（留空表示跟随全局默认参数）")
		}
	}
	if in.Prompt == "" || len([]rune(in.Prompt)) > schedPromptMaxLen {
		return "", "", sql.NullInt64{}, fmt.Errorf("需求描述必填且不超过 %d 字", schedPromptMaxLen)
	}
	if in.TimeoutMinutes < 1 || in.TimeoutMinutes > schedTimeoutMax {
		return "", "", sql.NullInt64{}, fmt.Errorf("超时须为 1..%d 分钟", schedTimeoutMax)
	}
	switch in.RepeatType {
	case "hourly":
		n, e := strconv.Atoi(strings.TrimSpace(in.RepeatEvery))
		if e != nil || n < 1 || n > 24 {
			return "", "", sql.NullInt64{}, fmt.Errorf("hourly 的间隔须为 1..24 小时")
		}
		repeatEvery = strconv.Itoa(n)
	case "weekly":
		repeatEvery, err = validateDayCSV(in.RepeatEvery, 1, 7, "weekly 须选择 1..7（星期几）")
		if err != nil {
			return "", "", sql.NullInt64{}, err
		}
	case "monthly":
		repeatEvery, err = validateDayCSV(in.RepeatEvery, 1, 31, "monthly 须选择 1..31（几号）")
		if err != nil {
			return "", "", sql.NullInt64{}, err
		}
	case "daily":
		// repeat_every 不使用
	case "once":
		if in.OnceAt == nil || strings.TrimSpace(*in.OnceAt) == "" {
			return "", "", sql.NullInt64{}, fmt.Errorf("一次性任务须指定触发时刻")
		}
		t, e := parseLocalTime(strings.TrimSpace(*in.OnceAt))
		if e != nil {
			return "", "", sql.NullInt64{}, fmt.Errorf("触发时刻格式不合法: %v", e)
		}
		onceAt = sql.NullInt64{Int64: t.UTC().Unix(), Valid: true}
	default:
		return "", "", sql.NullInt64{}, fmt.Errorf("repeat_type 须为 once/hourly/daily/weekly/monthly")
	}
	if in.RepeatType == "daily" || in.RepeatType == "weekly" || in.RepeatType == "monthly" {
		if _, e := time.Parse("15:04", in.TimeOfDay); e != nil {
			return "", "", sql.NullInt64{}, fmt.Errorf("time_of_day 须为 HH:MM")
		}
		timeOfDay = in.TimeOfDay
	}
	return repeatEvery, timeOfDay, onceAt, nil
}

// validateDayCSV 校验逗号分隔的整数列表，全部落在 [lo,hi]，去重排序后返回规范 CSV。
func validateDayCSV(s string, lo, hi int, help string) (string, error) {
	seen := map[int]bool{}
	var out []int
	for p := range strings.SplitSeq(strings.TrimSpace(s), ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		n, e := strconv.Atoi(p)
		if e != nil || n < lo || n > hi {
			return "", fmt.Errorf("%s", help)
		}
		if !seen[n] {
			seen[n] = true
			out = append(out, n)
		}
	}
	if len(out) == 0 {
		return "", fmt.Errorf("%s", help)
	}
	for i := 1; i < len(out); i++ { // out 长度小，插入排序足够
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	parts := make([]string, len(out))
	for i, n := range out {
		parts[i] = strconv.Itoa(n)
	}
	return strings.Join(parts, ","), nil
}

// parseLocalTime 按本地时区解析用户输入：RFC3339 或 'YYYY-MM-DD HH:MM'（秒缺省 0）。
func parseLocalTime(s string) (time.Time, error) {
	if t, e := time.ParseInLocation(time.RFC3339, s, time.Local); e == nil {
		return t, nil
	}
	return time.ParseInLocation("2006-01-02 15:04", s, time.Local)
}

// schedRowToOut 把一行定义转成前端输出（数值列与时间列均转整数，时间列为 unix 秒）。
func schedRowToOut(row dbop.Record) dbop.Record {
	out := dbop.Record{}
	maps.Copy(out, row)
	for _, k := range []string{"enabled", "timeout_minutes", "model_id", "is_public"} {
		if s, ok := out[k].(string); ok {
			if n, e := strconv.Atoi(s); e == nil {
				out[k] = n
			}
		}
	}
	out["created"] = out.Int("created")
	out["updated"] = out.Int("updated")
	if out["once_at"] != nil {
		out["once_at"] = out.Int("once_at")
	}
	return out
}

// schedSummary 是定义行附带的上一次执行摘要：该定义最近一条已触发的执行记录，
// 以及它所推进的任务终态与结果色。
// task 数据在 tasks.db（与主库是两个文件），因此只能按 task_id 单查拼装，不能 JOIN。
type schedSummary struct {
	At         int64  // schedule_exec.scheduled_at（unix 秒 UTC）
	Status     string // 该执行记录状态：running/done
	TaskID     string // 关联任务 ID（可能为空：触发前就失败）
	TaskStatus string // 关联任务终态（被清理时为空）
	Class      string // 关联任务结果色；空串 = 未走到通知步骤
}

// schedExecInfo 是 task 详情页展示的关联执行记录（定时任务生成的 task 才有）。
// 前端据此渲染「最近一次执行」并给一个切入执行会话的入口（查看入口收敛在详情页）。
type schedExecInfo struct {
	SessionID   string `json:"session_id"`
	ScheduledAt int64  `json:"scheduled_at"` // schedule_exec.scheduled_at（unix 秒 UTC）
	Status      string `json:"status"`       // pending/running/done
}

// schedExecOfTask 按 task_id 取该任务关联的执行记录（最近插入一条）。
// 同一 task 可能被重跑产生多条记录（pending 行会被重建），因此取 id 最大者；
// 无关联（普通任务，或定义已被级联删除）返回 false。
// schedule_exec 没有 task_id 索引：表只保留近期执行行（清理级联回收不挑状态），
// 全表扫代价可忽略；加索引会引入一次无谓的结构升级。
func schedExecOfTask(taskID string) (schedExecInfo, bool) {
	rec := dbop.QueryRow(cf.DB(), `SELECT session_id, scheduled_at, status FROM schedule_exec
		WHERE task_id=? ORDER BY id DESC LIMIT 1`, taskID)
	if rec["status"] == nil {
		return schedExecInfo{}, false
	}
	return schedExecInfo{
		SessionID:   rec.Str("session_id"),
		ScheduledAt: rec.Int("scheduled_at"),
		Status:      rec.Str("status"),
	}, true
}

// schedEnrichDefs 给定义记录补「下一次触发时刻」与「上一次执行摘要」（列表与详情共用）。
// 批量取执行记录后才逐定义拼装，避免按定义数逐条查库。
func schedEnrichDefs(rows dbop.Records) dbop.Records {
	out := make(dbop.Records, 0, len(rows))
	if len(rows) == 0 {
		return out
	}
	ids := make([]string, 0, len(rows))
	for _, row := range rows {
		if id := row.Str("id"); id != "" {
			ids = append(ids, id)
		}
	}
	next, last := schedExecSummaries(ids)
	modelNames := schedModelDisplayNames(rows)
	for _, row := range rows {
		id := row.Str("id")
		rec := schedRowToOut(row)
		rec["next_at"] = next[id]
		// 模型展示字段（只读，不参与执行解析）：按 model_id 批量取 vendor/name；
		// 取不到（模型已删）留空，前端标注「模型已失效」。
		rec["model_vendor"], rec["model_name"] = modelNames[row.Int("model_id")]
		rec["last_at"], rec["last_status"], rec["last_task_id"] = int64(0), "", ""
		rec["last_task_status"], rec["last_result_class"] = "", ""
		if s, ok := last[id]; ok {
			rec["last_at"] = s.At
			rec["last_status"] = s.Status
			rec["last_task_id"] = s.TaskID
			rec["last_task_status"] = s.TaskStatus
			rec["last_result_class"] = s.Class
		}
		out = append(out, rec)
	}
	return out
}

// schedModelDisplayNames 按定义行的 model_id 批量取 (vendor, name) 只读展示字段。
// 模型已删/悬空 id 不在返回值中，调用方以空串标注失效。
func schedModelDisplayNames(rows dbop.Records) map[int64][2]string {
	out := make(map[int64][2]string)
	ids := make([]any, 0, len(rows))
	seen := map[int64]bool{}
	for _, row := range rows {
		mid := row.Int("model_id")
		if mid <= 0 || seen[mid] {
			continue
		}
		seen[mid] = true
		ids = append(ids, mid)
	}
	if len(ids) == 0 {
		return out
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	for _, r := range dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT m.id, v.name AS vendor, m.name AS model FROM models m
		 JOIN vendors v ON v.id = m.vendor_id WHERE m.id IN (`+ph+")", ids...)) {
		out[r.Int("id")] = [2]string{r.Str("vendor"), r.Str("model")}
	}
	return out
}

// schedExecSummaries 按定义 ID 批量取下一次触发时刻与上一次执行摘要。
// 只接收当前用户自己的定义 ID：schedule_exec 没有 user_id 列，归属通过定义隔离。
func schedExecSummaries(schedIDs []string) (map[string]int64, map[string]schedSummary) {
	next := make(map[string]int64, len(schedIDs))
	last := make(map[string]schedSummary, len(schedIDs))
	if len(schedIDs) == 0 {
		return next, last
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(schedIDs)), ",")
	args := make([]any, len(schedIDs))
	for i, id := range schedIDs {
		args[i] = id
	}

	// 下一次触发：保存/编辑定义保证每个定义最多一条 pending，这里取最早一条以防历史脏数据。
	for _, r := range dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT schedule_id, scheduled_at FROM schedule_exec
		 WHERE status='pending' AND schedule_id IN (`+ph+`)`, args...)) {
		id, at := r.Str("schedule_id"), r.Int("scheduled_at")
		if cur, ok := next[id]; !ok || at < cur {
			next[id] = at
		}
	}

	// 上一次执行：按 id 取该定义最近插入的一条非 pending 记录。id 单调递增。
	execRows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT e.schedule_id, e.scheduled_at, e.status, e.task_id FROM schedule_exec e
		 JOIN (SELECT schedule_id, MAX(id) AS mid FROM schedule_exec
		       WHERE status<>'pending' AND schedule_id IN (`+ph+`) GROUP BY schedule_id) x
		   ON x.mid = e.id`, args...))
	for _, r := range execRows {
		last[r.Str("schedule_id")] = schedSummary{
			At:     r.Int("scheduled_at"),
			Status: r.Str("status"),
			TaskID: r.Str("task_id"),
		}
	}
	if tasksStore == nil { // tasks.db 未初始化：只回执行记录本身，不伪装成有任务终态
		return next, last
	}
	for id, s := range last {
		if s.TaskID == "" {
			continue
		}
		status, class, err := tasksStore.StatusOf(s.TaskID)
		if err != nil { // 任务已随清理删除：保留执行记录摘要，终态/结果色留空
			chatlog("sched_summary_task", "schedule", id, "task", s.TaskID, "err", err.Error())
			continue
		}
		s.TaskStatus, s.Class = status, class
		last[id] = s
	}
	return next, last
}

// handleListScheduledTasks GET /api/scheduled-tasks
// 查询参数：search（模糊匹配 name/prompt）、enabled（1/0）、repeat_type。
func handleListScheduledTasks(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	u := getUserByID(uid)
	isAdmin := u != nil && u.Bool("admin")
	// 可见性：管理员只读全部（含他人私有）；普通用户看自己的 + 公共任务。
	var conds []string
	var args []any
	if isAdmin {
		conds = []string{"1=1"}
	} else {
		conds = []string{"(user_id=? OR is_public=1)"}
		args = append(args, strconv.FormatUint(uid, 10))
	}
	uidStr := strconv.FormatUint(uid, 10)
	if s := strings.TrimSpace(arg.Get[string](a, "search")); s != "" {
		conds = append(conds, "(name LIKE ? OR prompt LIKE ?)")
		like := "%" + s + "%"
		args = append(args, like, like)
	}
	if s := arg.Get[string](a, "enabled"); s != "" {
		conds = append(conds, "enabled=?")
		args = append(args, s)
	}
	if s := arg.Get[string](a, "repeat_type"); s != "" {
		conds = append(conds, "repeat_type=?")
		args = append(args, s)
	}
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT * FROM scheduled_tasks WHERE `+strings.Join(conds, " AND ")+` ORDER BY created DESC`,
		args...))
	out := schedEnrichDefs(rows)
	for _, rec := range out { // is_owner 供前端判断只读（管理员/他人公共任务不可编辑）
		rec["is_owner"] = rec.Str("user_id") == uidStr
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_tasks": out})
}

// schedInputFromArgs 从请求参数（JSON body 已并入 args）读取表单字段。
func schedInputFromArgs(a *arg.Args) schedInput {
	return schedInput{
		Name:           arg.Get[string](a, "name"),
		Prompt:         arg.Get[string](a, "prompt"),
		ModelID:        arg.Get[int64](a, "model_id"),
		ModelParams:    arg.Get[string](a, "model_params"),
		TimeoutMinutes: arg.Get[int](a, "timeout_minutes"),
		RepeatType:     arg.Get[string](a, "repeat_type"),
		RepeatEvery:    arg.Get[string](a, "repeat_every"),
		TimeOfDay:      arg.Get[string](a, "time_of_day"),
		OnceAt:         strPtr(arg.Get[string](a, "once_at")),
		IsPublic:       arg.Get[bool](a, "is_public"),
		RunImmediately: arg.Get[bool](a, "run_immediately"),
	}
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// schedOnSaved 定义保存/启用后的联动：先清掉旧 pending（编辑时旧 pending 及其预创建
// 任务已由 schedDeletePendingExecs 物理删除），再排首条执行。勾选 runImmediately
// 仅在 hourly 规则下生效：一个主库事务内清旧 pending 并直插 status='running' 的
// now 记录（无 pending→claim 中间态），随后建 task 回写 task_id（失败仅告警，
// 不阻断排期）、预生成下一条 pending，再起后台执行（允许同定义并发，用户勾选即
// 明确要求）；其它规则记一条日志后落普通排期。周期定义每次走这里都按「当前时刻」
// 重算下一次（相位重新锚定），已排的旧 pending 作废重算。
func schedOnSaved(def schedDef, runImmediately bool) {
	if runImmediately && def.RepeatType != schedRepeatHourly {
		chatlog("sched_run_now_skip", "schedule", def.ID, "repeat_type", def.RepeatType)
	}
	schedDeletePendingExecs(def.ID)
	if runImmediately && def.RepeatType == schedRepeatHourly {
		now := time.Now().UTC()
		tx, done := dbop.Begin(cf.DB())
		var id int64
		// 事务只覆盖「清旧 + 插 running」；建 task、预生成下一条、起跑都在提交后做，
		// 否则事务持写锁期间再写同一库会撞 SQLITE_BUSY。
		dbop.Exec(tx, `DELETE FROM schedule_exec WHERE schedule_id=? AND status='pending'`, def.ID)
		res := dbop.Exec(tx, `INSERT INTO schedule_exec (schedule_id,scheduled_at,task_id,session_id,status) VALUES (?1,?2,'','','running')`,
			def.ID, now.Unix())
		id = dbop.LastInsertId(res)
		done(nil)
		if id > 0 {
			ex := schedExec{ID: id, ScheduleID: def.ID, ScheduledAt: now.Unix()}
			schedCreatePendingTask(def.ID, id, def, now)
			chatlog("sched_run_now", "exec", id, "schedule", def.ID)
			schedPrefetchNext(ex, def)
			schedStartRun(ex, def)
			return
		}
		chatlog("sched_run_now_insert_fail", "schedule", def.ID)
	}
	if at, planned := schedPlanFirstFire(def); planned {
		if id := schedInsertExec(def.ID, at); id > 0 {
			schedCreatePendingTask(def.ID, id, def, at)
		}
	}
}

// handleCreateScheduledTask POST /api/scheduled-tasks — 新建定义
func handleCreateScheduledTask(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	in := schedInputFromArgs(a)
	uid := currentUserUID(a)
	repeatEvery, timeOfDay, onceAt, err := validateSchedInput(&in, uid)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	id := uuid.Must(uuid.NewV7()).String()
	uidStr := strconv.FormatUint(uid, 10)
	dbop.Exec(cf.DB(), `INSERT INTO scheduled_tasks
	    (id,user_id,enabled,name,prompt,model_id,model_params,timeout_minutes,
	     repeat_type,repeat_every,time_of_day,once_at,is_public)
	    VALUES (?,?,1,?,?,?,?,?,?,?,?,?,?)`,
		id, uidStr, in.Name, in.Prompt, in.ModelID, in.ModelParams,
		in.TimeoutMinutes, in.RepeatType, repeatEvery, timeOfDay, onceAt, in.IsPublic)
	def, err := schedLoadDef(id)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("定义已保存但读取失败: %v", err)
	}
	schedOnSaved(def, in.RunImmediately)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_task": getSchedTask(id, uidStr)})
}

// getSchedTask 按 id 取单条定义：创建者本人或公共任务可读（管理员经 uid 传 0 也可读公共）；不存在返回 nil。
func getSchedTask(id, uid string) dbop.Record {
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT * FROM scheduled_tasks WHERE id=? AND (user_id=? OR is_public=1)`, id, uid))
	if len(rows) == 0 {
		return nil
	}
	return schedEnrichDefs(rows)[0]
}

// handleGetScheduledTask GET /api/scheduled-tasks/{id} — 详情
func handleGetScheduledTask(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	var row dbop.Record
	if u := getUserByID(uid); u != nil && u.Bool("admin") {
		rows := dbop.FetchRows(dbop.Query(cf.DB(),
			`SELECT * FROM scheduled_tasks WHERE id=?`, arg.Get[string](a, "id")))
		if len(rows) > 0 {
			row = schedEnrichDefs(rows)[0]
		}
	} else {
		row = getSchedTask(arg.Get[string](a, "id"), strconv.FormatUint(uid, 10))
	}
	if row == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_task": row})
}

// handleUpdateScheduledTask POST /api/scheduled-tasks/{id}/update — 全量更新定义
func handleUpdateScheduledTask(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := strconv.FormatUint(currentUserUID(a), 10)
	id := arg.Get[string](a, "id")
	if getSchedTask(id, uid) == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	old, err := schedLoadDef(id)
	if err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	// 一次性定义没有「下一次」可改，已触发过只能新建。
	if old.RepeatType == schedRepeatOnce && schedFired(id) {
		return hap.Reply(http.StatusBadRequest).WithHelp("一次性任务已触发过，无法再编辑；如需再次执行请新建一条")
	}
	in := schedInputFromArgs(a)
	uidNum := currentUserUID(a)
	repeatEvery, timeOfDay, onceAt, err := validateSchedInput(&in, uidNum)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	res := dbop.Exec(cf.DB(), `UPDATE scheduled_tasks SET
	    name=?,prompt=?,model_id=?,model_params=?,timeout_minutes=?,
	    repeat_type=?,repeat_every=?,time_of_day=?,once_at=?,is_public=?,updated=?
	    WHERE id=? AND user_id=?`,
		in.Name, in.Prompt, in.ModelID, in.ModelParams, in.TimeoutMinutes,
		in.RepeatType, repeatEvery, timeOfDay, onceAt, in.IsPublic, time.Now().Unix(), id, uid)
	if dbop.RowsAffected(res) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	// 保存会先物理删除旧 pending exec 及其预创建任务，再重建（见 schedOnSaved）。
	def, err := schedLoadDef(id)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp("定义已保存但读取失败: %v", err)
	}
	schedOnSaved(def, in.RunImmediately)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_task": getSchedTask(id, uid)})
}

// schedRescheduleOnEnable 启用定义时的重排期决策：周期定义（hourly/daily/weekly/monthly）
// 一律重排——跑过一轮不算「已触发过」，历史执行记录不得把定义锁死；
// 一次性定义保持原语义：已触发过（schedFired）则不重建（没有下一次可排）。
func schedRescheduleOnEnable(def schedDef) bool {
	return def.RepeatType != schedRepeatOnce || !schedFired(def.ID)
}

// handleSetScheduledTaskEnabled POST /api/scheduled-tasks/{id}/enabled — 启用/停用。
// 停用：物理删除 pending exec 及其预创建任务（不会再跑，不留死任务）。
// 启用：周期定义（hourly/daily/weekly/monthly）一律按当前时刻重算下一次并重建 pending
// 与预创建任务——跑过一轮不算「已触发过」，历史执行记录不影响重排期；
// 一次性定义保持原语义：已触发过（schedFired）不重建（没有下一次可排）。
func handleSetScheduledTaskEnabled(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := strconv.FormatUint(currentUserUID(a), 10)
	id := arg.Get[string](a, "id")
	enabled := arg.Get[bool](a, "enabled")
	res := dbop.Exec(cf.DB(),
		`UPDATE scheduled_tasks SET enabled=?, updated=? WHERE id=? AND user_id=?`,
		enabled, time.Now().Unix(), id, uid)
	if dbop.RowsAffected(res) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	if !enabled {
		schedDeletePendingExecs(id)
		return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_task": getSchedTask(id, uid)})
	}
	// 启用：读出定义再决定是否重排期。周期定义无论是否跑过都重建（schedOnSaved 内部
	// 先清 pending 再按当前时刻重算下一次）；once 已触发过则不重建。
	if def, err := schedLoadDef(id); err == nil && schedRescheduleOnEnable(def) {
		schedOnSaved(def, false)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"scheduled_task": getSchedTask(id, uid)})
}

// handleDeleteScheduledTask DELETE /api/scheduled-tasks/{id} — 删除定义。
// 删定义 ⇒ 该定义名下 pending（未跑）与 done（已跑完）的执行记录一并删除；
// running（正在跑）的保留：正在执行的那次照旧跑完，且定时任务覆盖层靠
// 「存在 running/pending 执行行」认会话，删光会让 agent 不再被要求收尾发通知。
// pending exec 上预创建的 planning 任务由 schedDeletePendingExecs 一并物理删除
// （tasks.db 与主库不同文件，不入同一事务，放在事务前执行）。三件事改两件事
// （删记录、删定义）在主库同一事务内完成。反之不成立：
// 清执行记录绝不反推删定义；周期定义只能手工删，once 定义由 GC 按 once_at
// 宽限期自动回收。
func handleDeleteScheduledTask(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := strconv.FormatUint(currentUserUID(a), 10)
	id := arg.Get[string](a, "id")
	if getSchedTask(id, uid) == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	schedDeletePendingExecs(id)
	tx, done := dbop.Begin(cf.DB())
	defer done(nil)
	dbop.Exec(tx, `DELETE FROM schedule_exec WHERE schedule_id=? AND status IN ('pending','done')`, id)
	res := dbop.Exec(tx,
		`DELETE FROM scheduled_tasks WHERE id=? AND user_id=?`, id, uid)
	if dbop.RowsAffected(res) == 0 {
		return hap.Reply(http.StatusNotFound).WithHelp("定时任务不存在")
	}
	return hap.Reply(http.StatusOK)
}

func registerScheduledTasks() {
	hap.Register(api.New("/api/scheduled-tasks").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("search").WithHelp("搜索关键字（匹配名称/需求描述）"),
			param.New[string]("enabled").WithHelp("状态筛选：1 启用 / 0 停用"),
			param.New[string]("repeat_type").WithHelp("重复规则筛选"),
		).WithActions(requireLogin, handleListScheduledTasks).WithHelp("列出当前用户的定时任务"),
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("任务名称"),
			param.New[string]("prompt").IsRequired().WithHelp("需求描述"),
			param.New[int64]("model_id").IsRequired().WithHelp("模型 ID（必填）"),
			param.New[string]("model_params").WithHelp("参数覆盖 JSON；留空=跟随全局默认"),
			param.New[int]("timeout_minutes").WithHelp("超时分钟数（1..1440）"),
			param.New[string]("repeat_type").IsRequired().WithHelp("once/hourly/daily/weekly/monthly"),
			param.New[string]("repeat_every").WithHelp("hourly: N；weekly: 星期几 CSV；monthly: 几号 CSV"),
			param.New[string]("time_of_day").WithHelp("HH:MM，daily/weekly/monthly 用"),
			param.New[string]("once_at").WithHelp("一次性触发时刻（本地时区）"),
			param.New[bool]("is_public").WithHelp("公共任务：所有人可见，完成通知发全体"),
		).WithActions(requireLogin, handleCreateScheduledTask).WithHelp("新建定时任务"),
	))

	hap.Register(api.New("/api/scheduled-tasks/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("任务 ID"),
		).WithActions(requireLogin, handleGetScheduledTask).WithHelp("定时任务详情"),
		handler.DELETE().WithParams(
			param.New[string]("id").IsRequired().WithHelp("任务 ID"),
		).WithActions(requireLogin, handleDeleteScheduledTask).WithHelp("删除定时任务定义"),
	))

	hap.Register(api.New("/api/scheduled-tasks/{id}/update").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("任务 ID"),
			param.New[string]("name").IsRequired().WithHelp("任务名称"),
			param.New[string]("prompt").IsRequired().WithHelp("需求描述"),
			param.New[int64]("model_id").IsRequired().WithHelp("模型 ID（必填）"),
			param.New[string]("model_params").WithHelp("参数覆盖 JSON；留空=跟随全局默认"),
			param.New[int]("timeout_minutes").WithHelp("超时分钟数"),
			param.New[string]("repeat_type").IsRequired().WithHelp("重复规则"),
			param.New[string]("repeat_every").WithHelp("规则参数 CSV"),
			param.New[string]("time_of_day").WithHelp("HH:MM"),
			param.New[string]("once_at").WithHelp("一次性触发时刻"),
			param.New[bool]("is_public").WithHelp("公共任务：所有人可见，完成通知发全体"),
		).WithActions(requireLogin, handleUpdateScheduledTask).WithHelp("更新定时任务"),
	))

	hap.Register(api.New("/api/scheduled-tasks/{id}/enabled").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("任务 ID"),
			param.New[bool]("enabled").IsRequired().WithHelp("true 启用 / false 停用"),
		).WithActions(requireLogin, handleSetScheduledTaskEnabled).WithHelp("启用/停用定时任务"),
	))
}

// —— 执行记录只读 API ——

// handleListScheduleExecs GET /api/scheduled-tasks/execs — 运行历史（只读）。
// 归属过滤：schedule_exec 无 user_id，通过 JOIN scheduled_tasks 判定；
// 定义已删除的记录不展示（无主记录谁都看不到），留在库里等 TTL 回收。
// 查询参数：schedule_id（按定义过滤）、status；按 scheduled_at 倒序，上限 500 条。
func handleListScheduleExecs(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := strconv.FormatUint(currentUserUID(a), 10)
	conds := []string{"t.user_id=?"}
	args := []any{uid}
	if s := arg.Get[string](a, "schedule_id"); s != "" {
		conds = append(conds, "e.schedule_id=?")
		args = append(args, s)
	}
	if s := arg.Get[string](a, "status"); s != "" {
		conds = append(conds, "e.status=?")
		args = append(args, s)
	}
	rows := dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT e.id, e.schedule_id, t.name AS schedule_name,
		        e.scheduled_at, e.task_id, e.session_id, e.status, e.created, e.updated
		 FROM schedule_exec e
		 JOIN scheduled_tasks t ON t.id = e.schedule_id
		 WHERE `+strings.Join(conds, " AND ")+`
		 ORDER BY e.scheduled_at DESC LIMIT 500`, args...))
	out := make(dbop.Records, 0, len(rows))
	for _, row := range rows {
		rec := dbop.Record{}
		maps.Copy(rec, row)
		if s, ok := rec["id"].(string); ok {
			if n, e := strconv.Atoi(s); e == nil {
				rec["id"] = n
			}
		}
		rec["scheduled_at"] = rec.Int("scheduled_at")
		rec["created"] = rec.Int("created")
		rec["updated"] = rec.Int("updated")
		out = append(out, rec)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"schedule_execs": out})
}

func registerScheduleExecs() {
	hap.Register(api.New("/api/scheduled-tasks/execs").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("schedule_id").WithHelp("按定时任务定义 ID 过滤"),
			param.New[string]("status").WithHelp("按状态过滤：pending/running/done"),
		).WithActions(requireLogin, handleListScheduleExecs).WithHelp("运行历史（只读，最多 500 条）"),
	))
}
