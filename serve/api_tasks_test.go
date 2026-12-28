package serve

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
)

// taskAccumStub 实现 task.TaskAccum，测试用空实现。
type taskAccumStub struct{}

func (taskAccumStub) Sink(taskID string) []string    { return nil }
func (taskAccumStub) Redirect(_, _ string) error     { return nil }
func (taskAccumStub) Finalize(_ string) error        { return nil }
func (taskAccumStub) TailExchange() (string, string) { return "", "" }

// setupTasksEnv 初始化 serve 环境 + tasks.db，返回 uid/device uuid。
func setupTasksEnv(t *testing.T) (uid uint64, dev string) {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18931, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"tasktester", "x", 1, "TaskTester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "tasktester")
	uid = row.Uint("id")
	loginCache.Store(uid, "tasktester")
	return uid, bindTestDevice(t, uid)
}

// doListTasks 调 GET /api/sessions/{sid}/tasks 并解码 data。
func doListTasks(t *testing.T, sid, dev string) map[string]any {
	t.Helper()
	u := fmt.Sprintf("/api/sessions/%s/tasks", sid)
	req := httptest.NewRequest("GET", u, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode response: %v\nbody: %s", err, rr.Body.String())
	}
	if env.Code != 0 && env.Code != http.StatusOK {
		t.Fatalf("code=%d body=%s", env.Code, rr.Body.String())
	}
	return env.Data
}

// execTaskNew 通过 task_new 工具创建任务，返回 task_id。
func execTaskNew(t *testing.T, workdir string) string {
	t.Helper()
	ts := task.Tools(tasksStore, taskAccumStub{}, &task.SessionCtx{Workdir: workdir, WorkdirValidator: func(string) error { return nil }})
	for _, tl := range ts {
		if tl.Name() != "task_new" {
			continue
		}
		args := fmt.Sprintf(`{"workdir":%q,"title":"T","description":"D"}`, workdir)
		parts, err := tl.Exec(context.Background(), args)
		if err != nil {
			t.Fatalf("task_new 执行失败: %v", err)
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(parts[0].Text), &m); err != nil {
			t.Fatalf("task_new 响应非法 JSON: %v body=%s", err, parts[0].Text)
		}
		if m["ok"] != true {
			t.Fatalf("task_new 失败: %v", m)
		}
		return m["task_id"].(string)
	}
	t.Fatal("task_new 工具未找到")
	return ""
}

// listTaskIDs 取 data.tasks 中的 task_id 列表。
func listTaskIDs(data map[string]any) []string {
	var out []string
	for _, it := range data["tasks"].([]any) {
		out = append(out, it.(map[string]any)["task_id"].(string))
	}
	return out
}

// TestHandleListTasks_UserLevel 验证 project home 指向 botany 内部目录（users/<login>/ 下）时任务归用户级：
// 同用户不同 sid 的两个会话（各自 workdir 作为 home）看到同一批用户级任务。
func TestHandleListTasks_UserLevel(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	login := "tasktester"

	// 两个会话：各自派生 workdir 作为 project home
	sidA := "0190d5d0-1234-7000-8000-0000000000a1"
	sidB := "0190d5d0-1234-7000-8000-0000000000a2"
	for _, sid := range []string{sidA, sidB} {
		dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
			sid, uid, "chat")
		home := filepath.Join(workDir, "users", login, sid, "workdir")
		if err := os.MkdirAll(home, 0755); err != nil {
			t.Fatal(err)
		}
		dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home)
	}

	// 在会话 A 的 workdir 上创建任务 → 归属应上提到用户级
	taskID := execTaskNew(t, filepath.Join(workDir, "users", login, sidA, "workdir"))

	// 会话 A 与 B 都应看到该任务（跨 session 可见）
	for _, sid := range []string{sidA, sidB} {
		data := doListTasks(t, sid, dev)
		ids := listTaskIDs(data)
		if len(ids) != 1 || ids[0] != taskID {
			t.Fatalf("会话 %s 期望看到任务 %s，实际 %v", sid, taskID, ids)
		}
	}
}

// TestHandleListTasks_ProjectHome 验证 project home 指向真实 git 项目时保持项目归属：
// 用户级任务不进项目会话列表，项目会话只看到自己项目的任务。
func TestHandleListTasks_ProjectHome(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	login := "tasktester"

	// 会话（home 指向 botany 内部 workdir）+ 用户级任务
	sidChat := "0190d5d0-1234-7000-8000-0000000000b1"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sidChat, uid, "chat")
	chatHome := filepath.Join(workDir, "users", login, sidChat, "workdir")
	if err := os.MkdirAll(chatHome, 0755); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sidChat, chatHome)
	chatTask := execTaskNew(t, chatHome)

	// 项目会话：home 指向真实 git 项目（带 origin remote）
	repo := initRepo(t, t.TempDir(), "foo.txt", "x\n")
	runShell(t, repo, "git", "remote", "add", "origin", "git@example.com:user/repo.git")
	sidCode := "0190d5d0-1234-7000-8000-0000000000b2"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sidCode, uid, "code")
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sidCode, repo)
	codeTask := execTaskNew(t, repo)

	// 项目会话只看到项目任务，不含用户级任务
	data := doListTasks(t, sidCode, dev)
	ids := listTaskIDs(data)
	if len(ids) != 1 || ids[0] != codeTask {
		t.Fatalf("项目会话期望只看到项目任务 %s，实际 %v", codeTask, ids)
	}
	for _, id := range ids {
		if id == chatTask {
			t.Fatal("用户级任务不应出现在项目会话列表")
		}
	}

	// 会话（home 指向 botany 内部 workdir）只看到用户级任务，不含项目任务
	dataChat := doListTasks(t, sidChat, dev)
	idsChat := listTaskIDs(dataChat)
	if len(idsChat) != 1 || idsChat[0] != chatTask {
		t.Fatalf("会话期望只看到用户级任务 %s，实际 %v", chatTask, idsChat)
	}
	if strings.Contains(fmt.Sprint(idsChat), codeTask) {
		t.Fatal("项目任务不应出现在 botany 内部 workdir 会话列表")
	}
}

// TestHandleListTasks_IncludesScheduledTasks 回归测试：列表包含定时任务生成的 task 行，
// 且 schedListSummaries 的 SQL 能正常执行。
// 历史 bug：cad76af 把 datetime('now','-24 hours') 改成 ? 时多留了一个右括号
// （OR updated > ?))），导致只要主库存在可见定时任务，GET /api/sessions/{id}/tasks
// 就 SQL 语法错误 panic（500，前端任务下拉显示"技术问题"红字）。
// 此前的 TestHandleListTasks_* 从不插 scheduled_tasks 行，schedListSummaries 在
// len(ids)==0 处提前返回，永远走不到这条 SQL，故未捕获该 bug。
func TestHandleListTasks_IncludesScheduledTasks(t *testing.T) {
	uid, dev := setupTasksEnv(t)
	sid := "0190d5d0-1234-7000-8000-0000000000c1"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "chat")

	// 主库：一条定时任务定义（setupTasksEnv 建的是 admin 用户，列表查询不做 user 过滤）。
	const schedID = "sched-list-1"
	dbop.Exec(cf.DB(), `INSERT INTO scheduled_tasks (id,user_id,enabled,name,prompt,repeat_type)
		VALUES (?, ?, 1, ?, ?, 'daily')`, schedID, fmt.Sprint(uid), "巡检", "跑一下")

	// tasks.db：定时任务生成的任务行（sched_id 非空、planning 态，应出现在列表）。
	taskID, err := tasksStore.CreateScheduledTask(schedID, "巡检任务", "跑一下", "")
	if err != nil {
		t.Fatalf("CreateScheduledTask: %v", err)
	}

	data := doListTasks(t, sid, dev)
	found := slices.Contains(listTaskIDs(data), taskID)
	if !found {
		t.Fatalf("任务列表应包含定时任务 %s，实际 %v", taskID, listTaskIDs(data))
	}
}
