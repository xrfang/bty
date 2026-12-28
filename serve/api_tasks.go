package serve

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleListTasks GET /api/sessions/{id}/tasks
//
// 返回任务摘要列表：当前项目归属的任务（sync_key 匹配）∪ 全局定时任务（S22）。
// 定时任务不绑定项目，任何项目、任何用户的列表里都出现同一批定时任务行；
// 无 project home（空窗期）时项目部分为空，但定时任务部分照常返回。
func handleListTasks(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	uidStr := strconv.FormatUint(uid, 10)
	u := getUserByID(uid)
	isAdmin := u != nil && u.Bool("admin")
	sid := arg.Get[string](a, "id")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	items := []task.TaskSummary{}
	rec := dbop.QueryRow(cf.DB(),
		`SELECT path FROM session_paths WHERE session_id=? AND is_home=1 LIMIT 1`, sid)
	if rec != nil {
		home := rec.Str("path")
		if key, err := task.BelongKeyFor(home); err == nil {
			items = append(items, tasksStore.ListSummaries(key)...)
		}
	}
	items = append(items, schedListSummaries(uidStr, isAdmin)...)
	// 统一排序：钉住 → 进行中（running、onhold）→ 待执行 → 执行完成 → 废弃，
	// 每类内按 updated 倒序（新的在上）。onhold 归入「进行中」档（明确取值；
	// 定时任务自身只有 planning/running/done，不会出现 onhold）。
	// 项目部分已由 ListSummaries 排过，合并后全局重排。
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Pinned != items[j].Pinned {
			return items[i].Pinned
		}
		if ri, rj := schedStatusRank(items[i].Status), schedStatusRank(items[j].Status); ri != rj {
			return ri < rj
		}
		return items[i].Updated > items[j].Updated
	})
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"tasks": items,
	})
}

// schedStatusRank 列表排序的状态档位：进行中（running/onhold）→ 待执行 → 完成 → 废弃。
func schedStatusRank(status string) int {
	switch status {
	case task.StatusRunning, task.StatusOnhold:
		return 0
	case task.StatusPlanning:
		return 1
	case task.StatusDone:
		return 2
	case task.StatusAbandoned:
		return 3
	}
	return 4
}

// schedListSummaries 全局定时任务在任务列表中的展示行（S22）：
//   - 已执行：tasks.db 中 sched_id 非空的任务。定时任务只有 planning/running/done 三态，
//     abandoned 一律不出现（含历史占位）；done 仅保留 24h 内更新的（R6：起点=行 updated）。
//   - 未执行：不再合成占位行——保存/每轮收尾都会预创建 planning 态真实任务并回写
//     exec.task_id，清单里永远只有真实任务行（详情可点）。
//   - R4：先查主库定义 ID，再按 ID 过滤任务（两库不同文件，不用 SQL JOIN）。
//   - 可见性：管理员全量；普通用户仅自己的（user_id=uid）+ 公共任务（is_public=1）。
func schedListSummaries(uidStr string, isAdmin bool) []task.TaskSummary {
	cond := ""
	var condArgs []any
	if !isAdmin {
		cond = " WHERE user_id=? OR is_public=1"
		condArgs = append(condArgs, uidStr)
	}
	rows := dbop.Query(cf.DB(), `SELECT id, user_id, is_public FROM scheduled_tasks`+cond, condArgs...)
	var ids []string
	var args []any
	vis := map[string][2]bool{} // sched_id -> (is_public, is_owner)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		id := r.Str("id")
		ids = append(ids, id)
		args = append(args, id)
		vis[id] = [2]bool{r.Int("is_public") == 1, r.Str("user_id") == uidStr}
		return true
	})
	if len(ids) == 0 {
		return nil
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args = append(args, time.Now().Unix()-86400)
	items := make([]task.TaskSummary, 0)
	rows = dbop.Query(tasksStore.DB(), `SELECT task_id, title, status, sync_key, updated, pinned, auto_advance,
		sched_id, result_class,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id AND status IN (2,3,4)) AS progress_done,
		(SELECT COUNT(*) FROM task_steps WHERE task_id=t.task_id) AS progress_total
		FROM tasks t
		WHERE sched_id IN (`+ph+`)
		  AND status <> 'abandoned'
		  AND (pinned = 1 OR status <> 'done'
		       OR updated > ?)`, args...)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		st := r.Str("status")
		items = append(items, task.TaskSummary{
			TaskID:        r.Str("task_id"),
			Title:         r.Str("title"),
			Status:        st,
			ProgressDone:  int(r.Int("progress_done")),
			ProgressTotal: int(r.Int("progress_total")),
			SyncKey:       r.Str("sync_key"),
			Updated:       r.Int("updated"),
			Pinned:        r.Int("pinned") == 1,
			AutoAdvance:   r.Int("auto_advance") == 1,
			SchedID:       r.Str("sched_id"),
			ResultClass:   r.Str("result_class"),
		})
		if v, ok := vis[items[len(items)-1].SchedID]; ok {
			items[len(items)-1].IsPublic = v[0]
			items[len(items)-1].IsOwner = v[1]
		}
		return true
	})
	return items
}

// handleSetTaskPin POST /api/tasks/{task_id}/pin - 设置任务订住状态。
func handleSetTaskPin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	taskID := arg.Get[string](a, "task_id")
	if err := tasksStore.SetPinned(taskID, arg.Get[bool](a, "pinned")); err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("任务不存在：%v", err)
	}
	return hap.Reply(http.StatusOK)
}

func registerTasks() {
	hap.Register(api.New("/api/sessions/{id}/tasks").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("会话 ID"),
		).WithActions(requireLogin, handleListTasks).WithHelp("获取会话项目的任务列表"),
	))
	hap.Register(api.New("/api/tasks/{task_id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("task_id").IsRequired().WithHelp("任务 ID"),
		).WithActions(requireLogin, handleTaskDetail).WithHelp("获取任务详情、步骤树与附加文档摘要"),
	))
	hap.Register(api.New("/api/tasks/{task_id}/docs/{doc_id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("task_id").IsRequired().WithHelp("任务 ID"),
			param.New[string]("doc_id").IsRequired().WithHelp("文档 ID"),
		).WithActions(requireLogin, handleTaskDoc).WithHelp("获取单篇附加文档正文"),
	))
	hap.Register(api.New("/api/tasks/{task_id}/pin").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("task_id").IsRequired().WithHelp("任务 ID"),
			param.New[bool]("pinned").IsRequired().WithHelp("订住状态"),
		).WithActions(requireLogin, handleSetTaskPin).WithHelp("设置任务订住状态"),
	))
}
