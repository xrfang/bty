package serve

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
)

// notifyEnvelope 解析工具返回的单条 text part 信封。
func notifyEnvelope(t *testing.T, parts []openai.ContentPart) map[string]any {
	t.Helper()
	if len(parts) != 1 || parts[0].Type != "text" {
		t.Fatalf("应返回单条 text part，实际 %+v", parts)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(parts[0].Text), &env); err != nil {
		t.Fatalf("信封不是合法 JSON: %v\n%s", err, parts[0].Text)
	}
	return env
}

// notifyCall 调一次 send_notification，返回信封。
func notifyCall(t *testing.T, sid string, a sendNotifyArgs) map[string]any {
	t.Helper()
	args, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("序列化入参失败: %v", err)
	}
	parts, err := newSendNotificationTool(sid).Exec(context.Background(), string(args))
	if err != nil {
		t.Fatalf("工具执行报错（应为信封内错误）: %v", err)
	}
	return notifyEnvelope(t, parts)
}

// notifyRows 返回通知表的 class/level 明细（按 target 展开的行）。
func notifyRows(t *testing.T) []dbop.Record {
	t.Helper()
	return dbop.FetchRows(dbop.Query(cf.DB(), `SELECT target, head, class, level FROM notifications ORDER BY target`))
}

// TestSendNotificationArgs send_notification 的入参校验：class 只收三色，head/body 不得为空。
func TestSendNotificationArgs(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	sid, err := updateSession(uid, "", "普通会话")
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	cases := []struct {
		name string
		args sendNotifyArgs
		msg  string
	}{
		{"非法颜色", sendNotifyArgs{Head: "h", Body: "b", Class: "green"}, "class 只支持"},
		{"空标题", sendNotifyArgs{Head: "  ", Body: "b", Class: task.ResultClassGreen}, "head 与 body"},
		{"空正文", sendNotifyArgs{Head: "h", Body: "", Class: task.ResultClassGreen}, "head 与 body"},
	}
	for _, c := range cases {
		env := notifyCall(t, sid, c.args)
		if env["ok"] != false {
			t.Fatalf("%s: 应返回 ok=false，实际 %v", c.name, env)
		}
		if reason, _ := env["reason"].(string); !strings.Contains(reason, c.msg) {
			t.Fatalf("%s: reason 应含 %q，实际 %q", c.name, c.msg, reason)
		}
	}
	if rows := notifyRows(t); len(rows) != 0 {
		t.Fatalf("校验失败不应发出通知，实际 %d 行", len(rows))
	}
}

// TestSendNotificationNormalSession 普通会话：只发通知（fan-out 全体用户），不回写任何任务。
func TestSendNotificationNormalSession(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	// 第二个用户，用于验证 fan-out
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"other", "x", 0, "Other")
	other := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE login=?`, "other").Uint("id")
	sid, err := updateSession(uid, "", "普通会话")
	if err != nil {
		t.Fatalf("建会话失败: %v", err)
	}
	env := notifyCall(t, sid, sendNotifyArgs{Head: "备份完成", Body: "已备份 3 个库", Class: task.ResultClassGreen})
	if env["ok"] != true {
		t.Fatalf("普通会话应发送成功，实际 %v", env)
	}
	if _, ok := env["task_id"]; ok {
		t.Fatalf("普通会话不应回写任务，实际 %v", env)
	}
	rows := notifyRows(t)
	if len(rows) != 2 {
		t.Fatalf("应 fan-out 给 2 个用户，实际 %d 行", len(rows))
	}
	targets := map[uint64]bool{}
	for _, r := range rows {
		targets[r.Uint("target")] = true
		if r.Str("class") != task.ResultClassGreen {
			t.Fatalf("通知 class 应与入参同值，实际 %q", r.Str("class"))
		}
		if int(r.Int("level")) != notifImportant {
			t.Fatalf("level 已收敛，应固定为 %d，实际 %d", notifImportant, r.Int("level"))
		}
	}
	if !targets[uid] || !targets[other] {
		t.Fatalf("fan-out 目标应含全部用户，实际 %v", targets)
	}
}

// TestSendNotificationScheduledSession 执行会话：通知发出且结果色写回该执行记录对应的任务。
func TestSendNotificationScheduledSession(t *testing.T) {
	uid, _ := setupTasksEnv(t)
	def := schedTestDefRow(t, uid, "sched-notify", "巡检", "检查服务", "once", nil)
	taskID, err := tasksStore.CreateScheduledTask(def.ID, def.Name, "等待调度", "")
	if err != nil {
		t.Fatalf("建占位任务失败: %v", err)
	}
	sid, err := schedNewSession(uid, "巡检")
	if err != nil {
		t.Fatalf("建执行会话失败: %v", err)
	}
	exID := schedTestExec(t, def.ID, time.Date(2025, 12, 1, 2, 0, 0, 0, time.UTC).Unix())
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='running', task_id=?, session_id=? WHERE id=?`,
		taskID, sid, exID)

	env := notifyCall(t, sid, sendNotifyArgs{Head: "巡检失败", Body: "服务 A 未启动", Class: task.ResultClassRed})
	if env["ok"] != true {
		t.Fatalf("执行会话应发送成功，实际 %v", env)
	}
	if env["task_id"] != taskID {
		t.Fatalf("信封应回报被写色的任务 %s，实际 %v", taskID, env["task_id"])
	}
	_, class := schedTestTaskStatus(t, taskID)
	if class != task.ResultClassRed {
		t.Fatalf("结果色应写回任务，实际 %q", class)
	}
	rows := notifyRows(t)
	if len(rows) != 1 {
		t.Fatalf("应 fan-out 给 1 个用户，实际 %d 行", len(rows))
	}
	if int(rows[0].Int("level")) != notifImportant {
		t.Fatalf("红色应为重要通知（level 2），实际 %d", rows[0].Int("level"))
	}
	if rows[0].Str("class") != task.ResultClassRed {
		t.Fatalf("通知 class 应与结果色同值，实际 %q", rows[0].Str("class"))
	}
}
