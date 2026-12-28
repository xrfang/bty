package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// handleTaskDetail GET /api/tasks/{task_id}
//
// 返回任务全字段 + 递归步骤树 + 附加文档摘要（复用 task.Store.Detail，与 task_get 工具同源）。
// 定时任务生成的 task（sched_id 非空）额外回带关联执行记录，供前端展示执行信息与
// 「打开执行会话」入口。
func handleTaskDetail(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	taskID := arg.Get[string](a, "task_id")
	d, steps, docs, err := tasksStore.Detail(taskID)
	if err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp(err.Error())
	}
	// sched_exec 为 nil（普通任务）时前端不渲染定时任务区。
	var schedExec *schedExecInfo
	if d.SchedID != "" {
		if info, ok := schedExecOfTask(taskID); ok {
			schedExec = &info
		}
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"task": d, "steps": steps, "docs": docs, "sched_exec": schedExec,
	})
}

// handleTaskDoc GET /api/tasks/{task_id}/docs/{doc_id}
//
// 单篇附加文档正文（按需取，正文可能较大，不随 Detail 返回）。
func handleTaskDoc(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	taskID := arg.Get[string](a, "task_id")
	docID := arg.Get[string](a, "doc_id")
	doc, err := tasksStore.GetDocContent(taskID, docID)
	if err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp(err.Error())
	}
	return hap.Reply(http.StatusOK).WithData(doc)
}
