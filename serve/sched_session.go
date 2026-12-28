package serve

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

const (
	// sessionOriginScheduled 是定时任务执行会话在 sessions.origin 中的取值。
	// 空串 = 用户会话（侧栏展示）；scheduled = 定时任务执行会话（侧栏过滤）。
	sessionOriginScheduled = "scheduled"

	// schedRecoverPrefix 是自愈恢复指令的固定前缀：恢复指令必须以它开头（便于
	// 识别与排查；自愈次数已改按 user 消息条数推算，不再靠该前缀计数）。
	schedRecoverPrefix = "[sched-recover]"
)

// schedOverlay 返回新建定义时预填的无人值守约束默认模板（静态文字，无 task_id 占位符）。
// 运行期不再有任何动态覆盖：约束由定义在创建时一次写入 task，会话侧不追加提示词。
func schedOverlay() string {
	return schedDefaultConstraints
}

// schedFirstPrompt 是执行会话的首轮用户消息：仅指向已立项的 task，极简形态。
func schedFirstPrompt(def schedDef, taskID string) string {
	return fmt.Sprintf("执行%s，不需要别的解释。", taskID)
}

// sessionOrigin 读会话来源；会话不存在或为空返回空串。
func sessionOrigin(sid string) string {
	rec := dbop.QueryRow(cf.DB(), `SELECT origin FROM sessions WHERE id=?`, sid)
	if rec["origin"] == nil {
		return ""
	}
	return rec.Str("origin")
}

// schedTaskOfSession 返回执行会话当前负责的 task（running 优先，其次 pending）；
// 普通会话或未关联执行记录返回空串。
func schedTaskOfSession(sid string) string {
	rec := dbop.QueryRow(cf.DB(), `SELECT task_id FROM schedule_exec
		WHERE session_id=? AND status IN ('running','pending')
		ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, rowid DESC LIMIT 1`, sid)
	if rec["task_id"] == nil {
		return ""
	}
	return rec.Str("task_id")
}

// schedNewSession 建一个定时任务执行会话：title 直接写闹钟名（非默认占位标题，
// 由此跳过 maybeUpdateTitle 的额外标题生成调用），origin='scheduled'（侧栏过滤）。
func schedNewSession(uid uint64, title string) (string, error) {
	return updateSessionWithOrigin(uid, "", title, sessionOriginScheduled)
}

// schedSel 解析执行会话本轮的生成参数：全局默认 + 定义固化参数的补丁。
// 与 chat 页一致：params 走 paramsPatch 同名 JSON 字段，不读会话基线（新会话无基线）。
func schedSel(def schedDef) chatParam {
	var defaults chatParam
	defaults.Load(cf.DB())
	return resolveChatParams(defaults, chatParam{}, schedSelPatch(def.ModelParams))
}

// schedSelPatch 把定义里的 model_params JSON 解析成参数补丁；空串或非法 JSON 返回 nil
// （即全部跟随全局默认）。
func schedSelPatch(raw string) *paramsPatch {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	var patch paramsPatch
	if err := json.Unmarshal([]byte(raw), &patch); err != nil {
		chatlog("sched_bad_params", "raw", raw, "err", err.Error())
		return nil
	}
	return &patch
}

// schedPickModel 解析执行会话使用的模型：按定义固化的 model_id 查 models JOIN vendors
// 取 (vendor, model)，条件与 GetModelByName 一致（自己的优先，其次全局）。查不到（模型已删/
// 停用/悬空 id）返回错误，交给 prepare 失败出口：直接判失败 + 红结果 + notifyResult，不进重试。
func schedPickModel(uid uint64, def schedDef) (vendor, model string, err error) {
	if def.ModelID <= 0 {
		return "", "", fmt.Errorf("定时任务未配置模型")
	}
	rows := dbop.FetchRows(dbop.Query(cf.DB(), `SELECT v.name AS vendor, m.name AS model FROM models m
		JOIN vendors v ON v.id = m.vendor_id
		WHERE m.id = ? AND m.is_active = 1 AND v.is_active = 1 AND v.owner_uid IN (0, ?)
		ORDER BY (v.owner_uid = ?) DESC LIMIT 1`, def.ModelID, uid, uid))
	if len(rows) == 0 {
		return "", "", fmt.Errorf("模型不可用: %d", def.ModelID)
	}
	return rows[0].Str("vendor"), rows[0].Str("model"), nil
}

// schedRunTurn 同步跑一个回合（runChat 自带 Register/Unregister 与 sessions.updated 心跳）。
// 声明为变量仅为测试可替换成假实现，运行期不修改。
var schedRunTurn = func(uid uint64, sid, content, vendor, model string, sel chatParam) {
	runChat(uid, sid, content, vendor, model, sel, nil, "")
}

// schedUID 把定义里的 user_id 文本转成 uid；非法或用户已不存在返回错误
// （LoginOf 对不存在的 uid 会 panic，必须先校验）。
func schedUID(userID string) (uint64, error) {
	uid, err := strconv.ParseUint(strings.TrimSpace(userID), 10, 64)
	if err != nil || uid == 0 {
		return 0, fmt.Errorf("定时任务归属用户非法: %q", userID)
	}
	rec := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE id=?`, uid)
	if rec["id"] == nil {
		return 0, fmt.Errorf("定时任务归属用户不存在: %d", uid)
	}
	return uid, nil
}

// schedIdleSince 返回会话最近一次活动（sessions.updated）距今的时长；
// 会话不存在返回错误。
func schedIdleSince(sid string) (time.Duration, error) {
	rec := dbop.QueryRow(cf.DB(), `SELECT updated FROM sessions WHERE id=?`, sid)
	if rec["updated"] == nil {
		return 0, fmt.Errorf("会话不存在: %s", sid)
	}
	at := time.Unix(rec.Int("updated"), 0)
	return time.Since(at), nil
}

// schedExecIdleSince 返回执行记录最近一次回写（认领 / 回写 task_id、session_id）距今的时长。
// 仅用于「记录里还没有会话」阶段的初始化窗口判定：此时 sessions.updated 不可用。
func schedExecIdleSince(execID int64) (time.Duration, error) {
	rec := dbop.QueryRow(cf.DB(), `SELECT updated FROM schedule_exec WHERE id=?`, execID)
	if rec["updated"] == nil {
		return 0, fmt.Errorf("执行记录不存在: %d", execID)
	}
	at := time.Unix(rec.Int("updated"), 0)
	return time.Since(at), nil
}

// schedCountRecover 推算自愈次数：定时任务每次执行只发一条指令，直接数该会话
// user 消息条数即可（首轮 1 条 ⇒ 已重试 = 条数 − 1），不再逐条读文本判前缀。
func schedCountRecover(uid uint64, sid string) int {
	folder, err := newBoundHistory(uid, sid)
	if err != nil {
		chatlog("sched_recover_count_fail", "sid", sid, "err", err.Error())
		return 0
	}
	n := max(len(folder.List("user"))-1, 0)
	return n
}

// schedRecoverPrompt 是自愈时追加给原会话的恢复指令（前缀固定，便于识别与排查）。
func schedRecoverPrompt(taskID string, n int) string {
	return fmt.Sprintf("%s 会话因中断/超时被调度器恢复（第 %d 次），请检查任务 %s 的当前进度并继续执行到终态，结束时用 send_notification 发送结果通知。",
		schedRecoverPrefix, n+1, taskID)
}

// schedMarkExec 回写执行记录的任务与会话（认领后即可供自愈定位）。
func schedMarkExec(exID int64, taskID, sessionID string) {
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET task_id=?, session_id=?, updated=? WHERE id=?`, taskID, sessionID, time.Now().Unix(), exID)
}

// schedExecDone 把执行记录置为结束（不影响定义）。sessionID 为空表示保留原值
// （任务已终态但会话未记录时不清掉历史）。
func schedExecDone(exID int64, taskID, sessionID string) {
	if sessionID == "" {
		dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='done', task_id=?, updated=? WHERE id=?`, taskID, time.Now().Unix(), exID)
		return
	}
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='done', task_id=?, session_id=?, updated=? WHERE id=?`,
		taskID, sessionID, time.Now().Unix(), exID)
}

// schedPauseDef 一次性定义跑完保留定义、置 enabled=0（不归档不删除，历史留在执行记录）。
func schedPauseDef(defID string) {
	dbop.Exec(cf.DB(), `UPDATE scheduled_tasks SET enabled=0, updated=? WHERE id=?`, time.Now().Unix(), defID)
}

// schedWarn 记一条调度侧日志；用 act.Catch 兜住 nil 以保持调用点简洁。
func schedWarn(msg string, kv ...any) {
	defer act.Catch(nil)
	chatlog(msg, kv...)
}
