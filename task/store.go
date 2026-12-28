// Package task 实现任务拆解机制：tasks.db 存储层 + task_* 工具集。
// LLM 不可见存储细节，只能通过 task_* 工具读写；存储与展示均用结构化 JSON。
package task

import (
	"bty/assets"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	_ "modernc.org/sqlite"
)

const (
	StatusPlanning  = "planning"
	StatusRunning   = "running"
	StatusDone      = "done"
	StatusOnhold    = "onhold"
	StatusAbandoned = "abandoned"
)

// 步骤级状态（task_steps.status）
const (
	StepPending = 0 // 未执行：唯一可被 task_plan 废弃的状态
	StepRunning = 1 // 执行中：引擎推进时自动置位
	StepSuccess = 2 // 成功：永久终态
	StepFailed  = 3 // 失败：永久终态，不可重试（重试内化于执行中）
	StepDiscard = 4 // 废弃：task_plan 重写时由 0 转变
)

// stepStatusName 步骤状态的中文展示名（错误提示与 API 展示用）。
var stepStatusName = map[int]string{
	StepPending: "未执行",
	StepRunning: "执行中",
	StepSuccess: "成功",
	StepFailed:  "失败",
	StepDiscard: "废弃",
}

// Task 对应 tasks 表一行。
type Task struct {
	TaskID       string
	SyncKey      string
	Title        string
	Description  string
	Constraints  string
	Status       string
	AutoAdvance  bool `json:"auto_advance"`
	StatusReason sql.NullString
	Workdir      string
	Pinned       bool
	SchedID      string // 来源定时任务定义 ID（空串=普通任务）
	ResultClass  string // 执行结果色（sched-green/yellow/red；空串=未走到通知步骤）
	System       bool   // 程序生成的系统任务；仅 task 包内部读取，不进任何序列化输出
}

// Step 对应 task_steps 表一行。
type Step struct {
	StepID      string
	TaskID      string
	ParentStep  sql.NullString
	Position    int
	Title       string
	Description string
	Constraints string
	Status      int
	Result      sql.NullString
}

// Store 封装 tasks.db 连接，task_* 工具集的唯一数据入口。
type Store struct {
	db *sql.DB
}

// Open 打开（必要时创建）tasks.db 并应用 assets/schema/tasks 下的 DDL。
// DDL 全部 IF NOT EXISTS，每次调用重放幂等。
func Open(path string) (s *Store, err error) {
	defer act.Catch(&err)
	act.Assert(os.MkdirAll(filepath.Dir(path), 0755))
	abs := act.Ensure(filepath.Abs(path)).Get[string](0)
	dsn := url.URL{Scheme: "file", Path: abs,
		// busy_timeout：该库 CLI 与 serve 并发写且缺 timeout，瞬时竞争会立即 BUSY，5s 足够抖动自愈；
		// _txlock=immediate：事务开头显式取写锁，避免"先读后写"升级路径被跳过 busy handler 而立即 BUSY；
		// _synchronous=NORMAL：WAL 下 NORMAL 不丢已提交事务（掉电最多丢最后一个 checkpoint），省去每次 commit 的逐次 fsync；
		// wal_autocheckpoint=0：连接池多连接轮换时 PASSIVE checkpoint 常因残留读标记无法 reset WAL，
		// 导致几乎每次 commit 都同步触发 checkpoint 并 fsync 主库文件。合并动作改由后台周期执行。
		RawQuery: "_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint=0&_txlock=immediate"}
	db := act.Ensure(sql.Open("sqlite", dsn.String())).Get[*sql.DB](0)
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	if err != nil {
		db.Close()
		act.Assert(err)
	}
	// 升级流程保证启动前 schema 已一致（先查后升），建表失败即 fail-fast
	if err := dbop.InitTables(db, sub); err != nil {
		db.Close()
		return nil, err
	}
	go checkpointLoop(db)
	return &Store{db: db}, nil
}

// checkpointLoop 周期性地把 WAL 合并回主库（TRUNCATE 模式顺带回收 WAL 空间）。
// 自动 checkpoint 已在 DSN 中关闭（见 Open），合并动作移到后台，避免占用写热路径。
// 库关闭后下一次 tick 的 PRAGMA 会报错，循环自行退出，无需显式停止机制。
func checkpointLoop(db *sql.DB) {
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if _, err := db.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return
		}
	}
}

// DB 返回底层连接，供 schema 结构检查等只读比对使用。
func (s *Store) DB() *sql.DB { return s.db }

// Close 关闭底层连接。
func (s *Store) Close() error { return s.db.Close() }

// PurgeExpired 物理删除终态且 updated 早于 cutoff 的 task，返回删除条数。
// 终态 = done / abandoned（搁置 / 等待不在内，搁置可能恢复）。
// 显示层（24h 隐藏）由 task/api.go SQL 过滤（status NOT IN done/abandoned OR updated > -24h）；
// 本函数做硬删兜底，避免终态条目无限累积；二者配合实现"24h 隐藏 + 7d 删除"分层。
// pinned 任务不受清理影响。task_steps 通过 schema FK CASCADE 自动清理。
func (s *Store) PurgeExpired(cutoff time.Duration) int {
	return s.PurgeExpiredAt(time.Now().Unix() - int64(cutoff.Seconds()))
}

// PurgeExpiredAt 按给定 cutoff（unix 秒）物理删除终态且 updated 早于 cutoff 的 task，返回删除条数。
// 与 PurgeExpired 同一口径，仅供调用方在多个清理器之间共享同一时间基准。
func (s *Store) PurgeExpiredAt(cutoffSec int64) int {
	// task_docs 无外键，先手动级联删除即将清理的任务的附加文档
	dbop.Exec(s.db, `DELETE FROM task_docs WHERE task_id IN (
		SELECT task_id FROM tasks WHERE status IN ('done','abandoned')
		AND pinned = 0 AND updated < ?)`, cutoffSec)
	res := dbop.Exec(s.db, `DELETE FROM tasks
		WHERE status IN ('done','abandoned') AND pinned = 0
		AND updated < ?`, cutoffSec)
	return int(dbop.RowsAffected(res))
}

// SetPinned 设置任务的订住状态；任务不存在时报错。
func (s *Store) SetPinned(taskID string, pinned bool) error {
	res := dbop.Exec(s.db, `UPDATE tasks SET pinned = ?, updated = ? WHERE task_id = ?`, pinned, time.Now().Unix(), taskID)
	if dbop.RowsAffected(res) == 0 {
		return fmt.Errorf("task not found: %s", taskID)
	}
	return nil
}

// getTask 按 task_id 读取任务；不存在时返回错误。
func (s *Store) getTask(taskID string) (Task, error) {
	rec := dbop.QueryRow(s.db, `SELECT task_id, sync_key, title, description,
		constraints, status, status_reason, auto_advance, workdir, pinned,
		sched_id, result_class, system FROM tasks WHERE task_id=?`, taskID)
	if rec["task_id"] == nil {
		return Task{}, fmt.Errorf("task not found: %s", taskID)
	}
	return Task{
		TaskID:       rec.Str("task_id"),
		SyncKey:      rec.Str("sync_key"),
		Title:        rec.Str("title"),
		Description:  rec.Str("description"),
		Constraints:  rec.Str("constraints"),
		Status:       rec.Str("status"),
		StatusReason: rec.NStr("status_reason"),
		AutoAdvance:  rec.Int("auto_advance") == 1,
		Workdir:      rec.Str("workdir"),
		Pinned:       rec.Int("pinned") == 1,
		SchedID:      rec.Str("sched_id"),
		ResultClass:  rec.Str("result_class"),
		System:       rec.Int("system") == 1,
	}, nil
}

// getSteps 读取任务全部步骤（含所有层级），按 parent + position 排序。
func (s *Store) getSteps(taskID string) []Step {
	rows := dbop.Query(s.db, `SELECT step_id, task_id, parent_step, position,
		title, description, constraints, status, result
		FROM task_steps WHERE task_id=? ORDER BY position`, taskID)
	var steps []Step
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		steps = append(steps, Step{
			StepID:      r.Str("step_id"),
			TaskID:      r.Str("task_id"),
			ParentStep:  r.NStr("parent_step"),
			Position:    int(r.Int("position")),
			Title:       r.Str("title"),
			Description: r.Str("description"),
			Constraints: r.Str("constraints"),
			Status:      int(r.Int("status")),
			Result:      r.NStr("result"),
		})
		return true
	})
	return steps
}

// stepTree 把拍平的步骤列表组装成树，返回顶层节点（子步骤按 position 升序）。
// 返回值第二项为 step_id → 节点索引，供快速定位。
func stepTree(steps []Step) (roots []*node, byID map[string]*node) {
	byID = make(map[string]*node, len(steps))
	for _, st := range steps {
		byID[st.StepID] = &node{step: st}
	}
	for _, st := range steps {
		n := byID[st.StepID]
		if st.ParentStep.Valid {
			if p, ok := byID[st.ParentStep.String]; ok {
				p.children = append(p.children, n)
				continue
			}
		}
		roots = append(roots, n)
	}
	// 兄弟按 position 排序（INSERT 顺序已保证，这里防御性再排一次）
	var sortKids func(ns []*node)
	sortKids = func(ns []*node) {
		sort.Slice(ns, func(i, j int) bool {
			return ns[i].step.Position < ns[j].step.Position
		})
		for _, n := range ns {
			sortKids(n.children)
		}
	}
	sortKids(roots)
	return roots, byID
}

// node 步骤树节点。
type node struct {
	step     Step
	children []*node
}

// each 前序遍历以 n 为根的子树（含自身）。
func (n *node) each(f func(*node)) {
	f(n)
	for _, c := range n.children {
		c.each(f)
	}
}

// leaf 是否叶子步骤（无子步骤的执行单元；父步骤是状态聚合器）。
func (n *node) leaf() bool { return len(n.children) == 0 }

// firstPendingLeaf 深度优先（先序）找第一个未执行（0）叶子。
func firstPendingLeaf(roots []*node) *node {
	for _, r := range roots {
		if r.leaf() {
			if r.step.Status == StepPending {
				return r
			}
			continue
		}
		if n := firstPendingLeaf(r.children); n != nil {
			return n
		}
	}
	return nil
}

// runningStep 返回执行中（1）的叶子步骤。父步骤是状态聚合器，其 1 是派生值，
// 不是执行单元，必须跳过（否则会误把父步骤当作汇报对象）。
func runningStep(roots []*node) *node {
	var walk func(ns []*node) *node
	walk = func(ns []*node) *node {
		for _, n := range ns {
			if n.leaf() {
				if n.step.Status == StepRunning {
					return n
				}
				continue
			}
			if r := walk(n.children); r != nil {
				return r
			}
		}
		return nil
	}
	return walk(roots)
}

// deriveParents 沿祖先链重算父步骤状态：任一子步骤执行中（1）→ 父为 1；
// 否则父 = 最后一个子步骤的状态。仅在 task_next_step 推进时调用。
func deriveParents(n *node, byID map[string]*node, set func(stepID string, status int)) {
	for cur := n; cur.step.ParentStep.Valid; {
		p, ok := byID[cur.step.ParentStep.String]
		if !ok {
			break
		}
		st := p.children[len(p.children)-1].step.Status
		for _, c := range p.children {
			if c.step.Status == StepRunning {
				st = StepRunning
				break
			}
		}
		if p.step.Status != st {
			set(p.step.StepID, st)
			p.step.Status = st
		}
		cur = p
	}
}

// Doc 对应 task_docs 表一行（不含 task_id 冗余字段）。
type Doc struct {
	DocID   string
	TaskID  string
	Title   string
	Content string
}

// getDoc 读取单篇附加文档；不存在或不属于该任务时返回错误。
func (s *Store) getDoc(taskID, docID string) (Doc, error) {
	rec := dbop.QueryRow(s.db, `SELECT doc_id, task_id, title, content FROM task_docs WHERE doc_id=?`, docID)
	if rec["doc_id"] == nil {
		return Doc{}, fmt.Errorf("doc not found: %s", docID)
	}
	if rec.Str("task_id") != taskID {
		return Doc{}, fmt.Errorf("doc not found: %s", docID)
	}
	return Doc{
		DocID:   rec.Str("doc_id"),
		TaskID:  rec.Str("task_id"),
		Title:   rec.Str("title"),
		Content: rec.Str("content"),
	}, nil
}

// getDocSummaries 返回任务附加文档摘要清单（不含正文），按 doc_id（UUID v7，时间有序）排序。
func (s *Store) getDocSummaries(taskID string) []DocSummary {
	rows := dbop.Query(s.db, `SELECT doc_id, title, updated FROM task_docs
		WHERE task_id=? ORDER BY doc_id`, taskID)
	out := make([]DocSummary, 0)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		out = append(out, DocSummary{
			DocID:   r.Str("doc_id"),
			Title:   r.Str("title"),
			Updated: r.Int("updated"),
		})
		return true
	})
	return out
}

// CreateTask 程序化建任务入口（serve 侧 schema 升级流程使用），与 task_new 工具
// 共享同一套校验 + BelongKeyFor 派生 + INSERT 语义。
// system=true 标记为系统任务（仅升级迁移任务），该标记不对 LLM 开放。
func (s *Store) CreateTask(workdir, title, description, constraints string, autoAdvance, system bool) (string, error) {
	if strings.TrimSpace(title) == "" {
		return "", errors.New("title 不能为空")
	}
	if strings.TrimSpace(description) == "" {
		return "", errors.New("description 不能为空")
	}
	syncKey, err := BelongKeyFor(workdir)
	if err != nil {
		return "", err
	}
	id := newID("task-")
	dbop.Exec(s.db, `INSERT INTO tasks
		(task_id, sync_key, workdir, title, description, constraints, status, auto_advance, system)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, syncKey, workdir, title, description, constraints, StatusPlanning, autoAdvance, system)
	return id, nil
}
