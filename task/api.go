package task

import (
	"fmt"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// TaskSummary 任务摘要（菜单列表用），字段镜像前端 Task 类型。
type TaskSummary struct {
	TaskID        string `json:"task_id"`
	Title         string `json:"title"`
	Status        string `json:"status"`
	ProgressDone  int    `json:"progress_done"`
	ProgressTotal int    `json:"progress_total"`
	SyncKey       string `json:"sync_key"`
	Updated       int64  `json:"updated"`
	Pinned        bool   `json:"pinned"`
	AutoAdvance   bool   `json:"auto_advance"`
	SchedID       string `json:"sched_id"`     // 来源定时任务定义 ID（空串=普通任务）
	ResultClass   string `json:"result_class"` // 执行结果色（空串=未走到通知步骤）
	IsPublic      bool   `json:"is_public"`    // 来源定时任务为公共任务（仅定时任务行有值）
	IsOwner       bool   `json:"is_owner"`     // 当前用户是来源定时任务的创建者
}

// TaskDetail 任务详情（详情页用）：Task 全字段 + 时间戳 + 当前步骤。
type TaskDetail struct {
	TaskID       string  `json:"task_id"`
	Title        string  `json:"title"`
	Description  string  `json:"description"`
	Constraints  string  `json:"constraints"`
	Status       string  `json:"status"`
	AutoAdvance  bool    `json:"auto_advance"`
	StatusReason *string `json:"status_reason"`
	SyncKey      string  `json:"sync_key"`
	Created      int64   `json:"created"`
	Updated      int64   `json:"updated"`
	SchedID      string  `json:"sched_id"`     // 来源定时任务定义 ID（''=普通任务）
	ResultClass  string  `json:"result_class"` // 执行结果色（空串=未走到通知步骤，按实心红展示）
	// 当前执行步（running 的叶子；无则 nil），详情页默认展开其祖先链
	CurrentStepID *string `json:"current_step_id"`
}

// StepNode 步骤树节点（GET /api/tasks/{id} 返回），递归 children。
type StepNode struct {
	StepID      string     `json:"step_id"`
	ParentStep  *string    `json:"parent_step"`
	Position    int        `json:"position"`
	Title       string     `json:"title"`
	Description string     `json:"description"`
	Constraints string     `json:"constraints"`
	Status      int        `json:"status"`
	Result      *string    `json:"result"`
	Children    []StepNode `json:"children"`
}

// TaskStepNode 步骤树节点（task_get 默认返回），递归 steps。
// 与 StepNode 的差异：不暴露 parent_step/position（LLM 无需）；
// children 改名 steps；result 与 steps 均 omitempty（无值时字段不出现）。
type TaskStepNode struct {
	StepID      string         `json:"step_id"`
	Title       string         `json:"title"`
	Description string         `json:"description"`
	Constraints string         `json:"constraints"`
	Status      int            `json:"status"`
	StatusText  string         `json:"status_text"`
	Result      *string        `json:"result,omitempty"`
	Steps       []TaskStepNode `json:"steps,omitempty"`
}

// convertNodes 递归把拍平步骤树的根节点转为 T 列表。
// Detail 与 task_get 共用此框架，避免重复实现。
func convertNodes[T any](roots []*node, conv func(*node, []T) T) []T {
	out := make([]T, 0, len(roots))
	for _, n := range roots {
		kids := convertNodes(n.children, conv)
		out = append(out, conv(n, kids))
	}
	return out
}

// toStepNode 单节点转 StepNode（serve 详情页 API 用，含 parent_step/position/children）。
func toStepNode(n *node, kids []StepNode) StepNode {
	sn := StepNode{
		StepID:      n.step.StepID,
		Position:    n.step.Position,
		Title:       n.step.Title,
		Description: n.step.Description,
		Constraints: n.step.Constraints,
		Status:      n.step.Status,
		Children:    kids,
	}
	if n.step.ParentStep.Valid {
		v := n.step.ParentStep.String
		sn.ParentStep = &v
	}
	if n.step.Result.Valid {
		v := n.step.Result.String
		sn.Result = &v
	}
	return sn
}

// truncateRunes 按 rune 截断超长文本，末尾标注原始字数。
func truncateRunes(s string, limit int) string {
	r := []rune(s)
	if len(r) <= limit {
		return s
	}
	return string(r[:limit]) + fmt.Sprintf("…[截断，共%d字]", len(r))
}

// toTaskStepNode 单节点转 TaskStepNode（task_get 默认返回用）。
// kids 为空时保持 Steps 为 nil（omitempty 生效，字段不出现）。
func toTaskStepNode(n *node, kids []TaskStepNode) TaskStepNode {
	ts := TaskStepNode{
		StepID:      n.step.StepID,
		Title:       n.step.Title,
		Description: n.step.Description,
		Constraints: n.step.Constraints,
		Status:      n.step.Status,
	}
	switch ts.Status {
	case 0:
		ts.StatusText = "未执行"
	case 1:
		ts.StatusText = "执行中"
	case 2:
		ts.StatusText = "成功"
	case 3:
		ts.StatusText = "失败"
	case 4:
		ts.StatusText = "废弃"
	}
	if n.step.Result.Valid {
		v := truncateRunes(n.step.Result.String, 4096)
		ts.Result = &v
	}
	if len(kids) > 0 {
		ts.Steps = kids
	}
	return ts
}

// ListSummaries 返回 sync_key 归属的任务摘要列表：
// done/abandoned 仅保留 24h 内更新（pinned 除外），其余状态总是显示；
// pinned 置顶，再按状态优先级 + updated 倒序。
func (s *Store) ListSummaries(syncKey string) []TaskSummary {
	rows := dbop.Query(s.db, `SELECT task_id, title, status, sync_key, updated, pinned, auto_advance,
		sched_id, result_class,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id AND status IN (2,3,4)) AS progress_done,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id) AS progress_total
		FROM tasks t
		WHERE sync_key = ?
		  AND (pinned = 1 OR status NOT IN ('done','abandoned')
		       OR updated > ?)
		ORDER BY pinned DESC,
			CASE status
				WHEN 'running' THEN 0
				WHEN 'onhold'  THEN 1
				WHEN 'planning' THEN 2
				WHEN 'done' THEN 3
				WHEN 'abandoned' THEN 4
			END,
			updated DESC`, syncKey, time.Now().Unix()-86400)
	items := make([]TaskSummary, 0)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		items = append(items, TaskSummary{
			TaskID:        r.Str("task_id"),
			Title:         r.Str("title"),
			Status:        r.Str("status"),
			ProgressDone:  int(r.Int("progress_done")),
			ProgressTotal: int(r.Int("progress_total")),
			SyncKey:       r.Str("sync_key"),
			Updated:       r.Int("updated"),
			Pinned:        r.Int("pinned") == 1,
			AutoAdvance:   r.Int("auto_advance") == 1,
			SchedID:       r.Str("sched_id"),
			ResultClass:   r.Str("result_class"),
		})
		return true
	})
	return items
}

// List task_list 工具的裸查询：cutoff 为 unix 秒下限，
// syncKey 非空时按归属过滤。无折叠、无状态优先级排序，展示策略由调用方（LLM）决定。
func (s *Store) List(syncKey string, cutoff int64) []TaskSummary {
	q := `SELECT task_id, title, status, sync_key, updated, auto_advance,
		sched_id, result_class,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id AND status IN (2,3,4)) AS progress_done,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id) AS progress_total
		FROM tasks t
		WHERE updated >= ?`
	args := []any{cutoff}
	if syncKey != "" {
		q += ` AND sync_key = ?`
		args = append(args, syncKey)
	}
	q += ` ORDER BY updated DESC`
	rows := dbop.Query(s.db, q, args...)
	items := make([]TaskSummary, 0)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		items = append(items, TaskSummary{
			TaskID:        r.Str("task_id"),
			Title:         r.Str("title"),
			Status:        r.Str("status"),
			ProgressDone:  int(r.Int("progress_done")),
			ProgressTotal: int(r.Int("progress_total")),
			Updated:       r.Int("updated"),
			AutoAdvance:   r.Int("auto_advance") == 1,
			SyncKey:       r.Str("sync_key"),
			SchedID:       r.Str("sched_id"),
			ResultClass:   r.Str("result_class"),
		})
		return true
	})
	return items
}

// DocSummary 附加文档摘要（详情页标签栏用，不含正文）。
type DocSummary struct {
	DocID   string `json:"doc_id"`
	Title   string `json:"title"`
	Updated int64  `json:"updated"`
}

// DocContent 单篇附加文档正文（按需取，避免 Detail 全量返回大正文）。
type DocContent struct {
	DocID   string `json:"doc_id"`
	Title   string `json:"title"`
	Content string `json:"content"`
}

// GetDocContent 读取任务的单篇附加文档正文；不存在或不属于该任务时报错。
func (s *Store) GetDocContent(taskID, docID string) (DocContent, error) {
	doc, err := s.getDoc(taskID, docID)
	if err != nil {
		return DocContent{}, err
	}
	return DocContent{DocID: doc.DocID, Title: doc.Title, Content: doc.Content}, nil
}

// Detail 返回任务详情 + 递归步骤树（复用 stepTree）+ 附加文档摘要。
func (s *Store) Detail(taskID string) (TaskDetail, []StepNode, []DocSummary, error) {
	rec := dbop.QueryRow(s.db, `SELECT task_id, sync_key, title, description,
		constraints, status, status_reason, auto_advance, sched_id, result_class,
		created, updated FROM tasks WHERE task_id=?`, taskID)
	if rec["task_id"] == nil {
		return TaskDetail{}, nil, nil, fmt.Errorf("task not found: %s", taskID)
	}
	d := TaskDetail{
		TaskID:      rec.Str("task_id"),
		Title:       rec.Str("title"),
		Description: rec.Str("description"),
		Constraints: rec.Str("constraints"),
		Status:      rec.Str("status"),
		AutoAdvance: rec.Int("auto_advance") == 1,
		SyncKey:     rec.Str("sync_key"),
		SchedID:     rec.Str("sched_id"),
		ResultClass: rec.Str("result_class"),
		Created:     rec.Int("created"),
		Updated:     rec.Int("updated"),
	}
	if rec["status_reason"] != nil {
		v := rec.Str("status_reason")
		d.StatusReason = &v
	}
	roots, _ := stepTree(s.getSteps(taskID))
	if cur := runningStep(roots); cur != nil {
		v := cur.step.StepID
		d.CurrentStepID = &v
	}
	return d, convertNodes(roots, toStepNode), s.getDocSummaries(taskID), nil
}

// WriteDoc 程序化写入任务附加文档（serve 侧生成升级任务用），与 task_doc 工具同语义：
// docID 为空新建，否则整体覆盖。
func (s *Store) WriteDoc(taskID, docID, title, content string) error {
	_, err := s.taskDocWrite(taskID, docID, title, content)
	return err
}

// Plan 程序化写入任务计划（serve 侧生成升级任务用），与 task_plan 工具同语义。
func (s *Store) Plan(taskID, parentStep string, steps []map[string]string) (any, error) {
	return s.taskPlan(taskID, parentStep, steps)
}
