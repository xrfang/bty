package task

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// 执行结果色（tasks.result_class）的三个保留值。
// 由执行会话的 send_notification 工具或调度器自愈耗尽写入；通知 class 与此列同值，
// 前端菱形图标与通知中心着色都从这里取（单一来源）。
// 空值 = 未走到通知步骤 → 按实心红展示（未发通知本身即异常信号，不引入第四色）。
const (
	ResultClassGreen  = "sched-green"  // 正常成功
	ResultClassYellow = "sched-yellow" // 成功但结果含警示
	ResultClassRed    = "sched-red"    // 失败或需立即关注的告警
)

// validResultClass 允许的取值集合（空串表示清空/未着色）。
func validResultClass(class string) bool {
	switch class {
	case "", ResultClassGreen, ResultClassYellow, ResultClassRed:
		return true
	}
	return false
}

// CreateScheduledTask 为定时任务创建执行 task（调度器触发执行时立项，一次执行一条全新 task，绝不复用）。
// 与 CreateTask（task_new）的差异：
//   - sync_key / workdir 均为空：定时任务不绑定项目 —— 任务列表取数时定时任务
//     作为全局行无条件并入（不按 sync_key 过滤），对所有项目、所有用户可见；
//     同时该 task 对所有用户可见（详情 API 按 task_id 直达，无项目/用户过滤）；
//   - sched_id 记录来源定义，供列表标记与清理级联使用；
//   - auto_advance 恒为 1：执行会话无人值守，步骤间不能停下等用户确认；
//   - constraints 由定义预填，创建时一次写入，运行期不再改写；
//   - system=1 保留，仅影响 task_update 的字段护栏，不再限制 task_plan。
func (s *Store) CreateScheduledTask(schedID, title, description, constraints string) (string, error) {
	if strings.TrimSpace(schedID) == "" {
		return "", errors.New("schedID 不能为空")
	}
	if strings.TrimSpace(title) == "" {
		return "", errors.New("title 不能为空")
	}
	if strings.TrimSpace(description) == "" {
		return "", errors.New("description 不能为空")
	}
	id := newID("task-")
	dbop.Exec(s.db, `INSERT INTO tasks
		(task_id, sync_key, workdir, title, description, constraints, status, auto_advance, sched_id, system)
		VALUES (?, '', '', ?, ?, ?, ?, 1, ?, 1)`,
		id, title, description, constraints, StatusPlanning, schedID)
	return id, nil
}

// StartScheduledTask 调度器把待执行任务推入运行：纯状态转移 planning→running。
// description / constraints 由定义在创建时一次写入，运行期不再改写。
// 步骤列表保持为空——规划由执行会话的 agent 用 task_plan 自做，系统不预规划。
// 与 SetStatus 同属系统侧写入：不走 LLM 状态机矩阵，但受「状态单向」约束——
// 仅 planning（待执行/首发态）允许推入 running，终态任务不得被拉回 running。
func (s *Store) StartScheduledTask(taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return errors.New("taskID 不能为空")
	}
	res := dbop.Exec(s.db, `UPDATE tasks SET status=?, status_reason=NULL, updated=?
		WHERE task_id=? AND status=?`,
		StatusRunning, time.Now().Unix(), taskID, StatusPlanning)
	if dbop.RowsAffected(res) == 0 {
		rec := dbop.QueryRow(s.db, `SELECT status FROM tasks WHERE task_id=?`, taskID)
		if rec["status"] == nil {
			return fmt.Errorf("task not found: %s", taskID)
		}
		return fmt.Errorf("task %s 状态为 %s，仅待执行（planning）可推入 running（状态单向，终态不得复活）", taskID, rec.Str("status"))
	}
	return nil
}

// DeleteScheduledTask 物理删除一条定时任务预创建的 task（调度器有权直接清理，不走废弃态）。
// 用于定义被编辑/禁用/删除时清掉对应 pending 任务，避免清单里留下永远不会执行的 planning 行。
// task_steps 通过 schema FK ON DELETE CASCADE 自动清理；task_docs 无外键，需手动级联。
// 仅允许删除 planning 态任务：running 及终态任务属于执行历史，不在调度器清理范围。
func (s *Store) DeleteScheduledTask(taskID string) error {
	if strings.TrimSpace(taskID) == "" {
		return errors.New("taskID 不能为空")
	}
	tx, done := dbop.Begin(s.db)
	defer done(nil)
	dbop.Exec(tx, `DELETE FROM task_docs WHERE task_id=?`, taskID)
	res := dbop.Exec(tx, `DELETE FROM tasks WHERE task_id=? AND status=?`, taskID, StatusPlanning)
	if dbop.RowsAffected(res) == 0 {
		rec := dbop.QueryRow(tx, `SELECT status FROM tasks WHERE task_id=?`, taskID)
		if rec["status"] == nil {
			return fmt.Errorf("task not found: %s", taskID)
		}
		return fmt.Errorf("task %s 状态为 %s，仅 planning 态预创建任务可被调度器物理删除", taskID, rec.Str("status"))
	}
	return nil
}

// SetResultClass 按 task_id 写入执行结果色（空串表示清空）。
// class 只接受三个保留值或空串，避免前端着色出现未定义色。
func (s *Store) SetResultClass(taskID, class string) error {
	if !validResultClass(class) {
		return fmt.Errorf("非法结果色: %q", class)
	}
	res := dbop.Exec(s.db, `UPDATE tasks SET result_class = ?, updated = ? WHERE task_id = ?`, class, time.Now().Unix(), taskID)
	if dbop.RowsAffected(res) == 0 {
		return fmt.Errorf("task not found: %s", taskID)
	}
	return nil
}

// SetResultClassBySched 按定义 ID 写入执行结果色，作用于该定义最近创建的任务
// （同一时刻一个定义最多一个活跃任务）。
func (s *Store) SetResultClassBySched(schedID, class string) error {
	if !validResultClass(class) {
		return fmt.Errorf("非法结果色: %q", class)
	}
	res := dbop.Exec(s.db, `UPDATE tasks SET result_class = ?, updated = ?
		WHERE task_id = (SELECT task_id FROM tasks WHERE sched_id = ?
			ORDER BY rowid DESC LIMIT 1)`, class, time.Now().Unix(), schedID)
	if dbop.RowsAffected(res) == 0 {
		return fmt.Errorf("schedule task not found: %s", schedID)
	}
	return nil
}

// StatusOf 读取任务状态与结果色（调度器判定是否终态、serve 侧展示结果色用）。
// 比 Detail 轻：只取两列，可在轮询里按 task_id 反复调用。
func (s *Store) StatusOf(taskID string) (status, resultClass string, err error) {
	rec := dbop.QueryRow(s.db, `SELECT status, result_class FROM tasks WHERE task_id = ?`, taskID)
	if rec["status"] == nil {
		return "", "", fmt.Errorf("task not found: %s", taskID)
	}
	return rec.Str("status"), rec.Str("result_class"), nil
}

// SetStatus 系统侧状态写入（调度器失败收尾置 done 等）。
// 不校验状态机：状态机矩阵面向 LLM（task_update），系统侧只保证取值合法与原因落库，
// 但受「状态单向」约束：终态（done/abandoned）与待人工处理（onhold）不得被改写为
// 其他状态（写同值除外）。task_update 面向 LLM 侧仍走完整校验，两条路径不互相替代。
func (s *Store) SetStatus(taskID, status, reason string) error {
	switch status {
	case StatusPlanning, StatusRunning, StatusDone, StatusOnhold, StatusAbandoned:
	default:
		return fmt.Errorf("非法状态: %q", status)
	}
	res := dbop.Exec(s.db, `UPDATE tasks SET status = ?, status_reason = ?, updated = ? WHERE task_id = ?
		AND (status = ? OR status NOT IN (?, ?, ?))`,
		status, nilIfEmpty(reason), time.Now().Unix(), taskID, status, StatusDone, StatusAbandoned, StatusOnhold)
	if dbop.RowsAffected(res) == 0 {
		rec := dbop.QueryRow(s.db, `SELECT status FROM tasks WHERE task_id=?`, taskID)
		if rec["status"] == nil {
			return fmt.Errorf("task not found: %s", taskID)
		}
		return fmt.Errorf("task %s 已处于 %s（终态/待人工处理），拒绝系统侧改写为 %s（状态单向）", taskID, rec.Str("status"), status)
	}
	return nil
}
