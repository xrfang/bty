package serve

import (
	"fmt"
	"strings"

	"bty/task"

	"go.xrfang.cn/dbop/v2"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// sendNotifyArgs 是 send_notification 工具的入参。
type sendNotifyArgs struct {
	Head  string `json:"head"`
	Body  string `json:"body"`
	Class string `json:"class"`
}

// newSendNotificationTool 构造 send_notification 工具：head/body 必填，class 三色必选。
// 通知经 PublishNotification fan-out 给全体用户。若本会话是定时任务执行会话，
// 同一结果色写回该任务的 result_class（任务列表图标与通知着色同源）；
// 普通会话只发通知、不落色——这是通用工具，不是定时任务专用。
func newSendNotificationTool(sid string) *tool.Tool {
	return tool.New("send_notification", "向用户发送一条执行结果通知（通知中心可见；sched-red 另以需确认的横幅展示）。head 为一句话结论，body 必须自包含：只读通知也要能明白做了什么、结果是什么、异常在哪。class 必填：sched-green=正常成功；sched-yellow=成功但结果含需留意的问题；sched-red=失败或需立即关注的告警。").
		Params(
			tool.String("head").Desc("一句话结论，作为通知标题").Required(),
			tool.String("body").Desc("自包含正文：做了什么、结果如何、异常在哪").Required(),
			tool.String("class").Desc("结果色：sched-green=正常成功 / sched-yellow=成功但含需留意的问题 / sched-red=失败或需立即关注的告警").Enum(task.ResultClassGreen, task.ResultClassYellow, task.ResultClassRed).Required(),
		).Func(func(a sendNotifyArgs) ([]openai.ContentPart, error) {
		return sendNotification(sid, a), nil
	}).Serial()
}

// schedNotifyForSession 按会话归属的定时任务定义路由通知：会话属于某个定时任务
// 执行时，公共任务发全体、私有任务只发创建者；定义查不到（含普通会话）保持
// 全体 fan-out（通用工具语义不变）。
func schedNotifyForSession(sid, class, head, body string) error {
	rec := dbop.QueryRow(cf.DB(), `SELECT schedule_id FROM schedule_exec
		WHERE session_id=? AND schedule_id != ''
		ORDER BY rowid DESC LIMIT 1`, sid)
	if rec["schedule_id"] != nil {
		if def, err := schedLoadDef(rec.Str("schedule_id")); err == nil {
			return schedNotifyForDef(def, class, head, body)
		}
	}
	return notifyResult(class, head, body)
}

// sendNotification 校验入参、发布通知，并在定时任务执行会话中回写结果色。
// 返回信封而非 error：参数问题是可自纠的（loadErr 让前端得到 warn 而不是 failed）。
func sendNotification(sid string, a sendNotifyArgs) []openai.ContentPart {
	head, body := strings.TrimSpace(a.Head), strings.TrimSpace(a.Body)
	if head == "" || body == "" {
		return loadErr("invalid", "head 与 body 都不能为空")
	}
	switch a.Class {
	case task.ResultClassGreen, task.ResultClassYellow, task.ResultClassRed:
	default:
		return loadErr("invalid", fmt.Sprintf("class 只支持 %s/%s/%s，got %q",
			task.ResultClassGreen, task.ResultClassYellow, task.ResultClassRed, a.Class))
	}
	// uid 只用于确认会话存在：通知是 fan-out 全体用户，与调用者身份无关。
	if sessionOwner(sid) == 0 {
		return loadErr("invalid", "当前会话不存在，无法发送通知")
	}
	if err := schedNotifyForSession(sid, a.Class, head, body); err != nil {
		return loadErr("invalid", "发送通知失败: "+err.Error())
	}
	out := map[string]any{"class": a.Class, "head": head}
	if taskID := schedTaskOfSession(sid); taskID != "" && tasksStore != nil {
		out["task_id"] = taskID
		if err := tasksStore.SetResultClass(taskID, a.Class); err != nil {
			// 通知已发出，只是结果色没落库（任务列表会按未着色=红展示），如实告知调用方。
			out["warning"] = "结果色写回任务失败: " + err.Error()
			schedWarn("notify_class_fail", "sid", sid, "task", taskID, "err", err.Error())
		}
	}
	return loadOK(out)
}
