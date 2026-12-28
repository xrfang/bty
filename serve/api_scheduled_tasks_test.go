package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/goup"
)

// setupSchedEnv 初始化 serve 环境 + 两个用户，返回 uid/device。
func setupSchedEnv(t *testing.T) (uid uint64, dev string, dev2 string) {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18941, tmp)
	register()
	initTasksDB() // 保存定义会立项占位 task，CRUD 用例需要 tasks.db
	t.Cleanup(func() { tasksStore = nil })
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"schedtester", "x", 1, "SchedTester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "schedtester")
	uid = row.Uint("id")
	loginCache.Store(uid, "schedtester")
	dev = bindTestDevice(t, uid)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"schedother", "x", 0, "SchedOther")
	row2 := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "schedother")
	uid2 := row2.Uint("id")
	loginCache.Store(uid2, "schedother")
	dev2 = bindTestDevice(t, uid2)
	// 种一个全局可用模型（owner_uid=0），供定义保存的 model_id 强校验使用
	dbop.Exec(cf.DB(), `INSERT INTO vendors (name, base_url, api_key, charge_by) VALUES ('vendor-x', 'https://x.example', 'k', 'token')`)
	vrow := dbop.QueryRow(cf.DB(), `SELECT id FROM vendors WHERE name='vendor-x'`)
	dbop.Exec(cf.DB(), `INSERT INTO models (vendor_id, name) VALUES (?, 'model-x')`, vrow.Int("id"))
	return uid, dev, dev2
}

// doSched 调用定时任务 API 并解码响应。
func doSched(t *testing.T, dev, method, path, jsonBody string) (int, *goup.Reply) {
	t.Helper()
	var req *http.Request
	if jsonBody != "" {
		req = httptest.NewRequest(method, path, strings.NewReader(jsonBody))
		req.Header.Set("Content-Type", "application/json")
	} else {
		req = httptest.NewRequest(method, path, nil)
	}
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var r goup.Reply
	if err := json.Unmarshal(rr.Body.Bytes(), &r); err != nil {
		t.Fatalf("decode response: %v\nbody: %s", err, rr.Body.String())
	}
	return rr.Code, &r
}

func schedCreateBody(name string) string {
	return fmt.Sprintf(`{"name":%q,"prompt":"do something","model_id":1,`+
		`"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`, name)
}

func TestScheduledTasksCRUD(t *testing.T) {
	_, dev, dev2 := setupSchedEnv(t)

	// 新建
	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", schedCreateBody("alarm"))
	if code != 200 || r.Code != 200 {
		t.Fatalf("create: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	data := r.Data.(map[string]any)
	task := data["scheduled_task"].(map[string]any)
	id, _ := task["id"].(string)
	if id == "" {
		t.Fatal("create returned no id")
	}

	// 列表 + 搜索
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks?search=alarm", "")
	list := r.Data.(map[string]any)["scheduled_tasks"].([]any)
	if code != 200 || len(list) != 1 {
		t.Fatalf("list search: http=%d n=%d", code, len(list))
	}
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks?repeat_type=hourly", "")
	if n := len(r.Data.(map[string]any)["scheduled_tasks"].([]any)); n != 0 {
		t.Fatalf("filter hourly: n=%d", n)
	}

	// 详情
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks/"+id, "")
	if code != 200 || r.Code != 200 {
		t.Fatalf("get: http=%d code=%d", code, r.Code)
	}

	// 用户隔离：他人不可见
	if c, r := doSched(t, dev2, "GET", "/api/scheduled-tasks/"+id, ""); r.Code != 404 {
		t.Fatalf("other user get: http=%d code=%d", c, r.Code)
	}
	if c, r := doSched(t, dev2, "DELETE", "/api/scheduled-tasks/"+id, ""); r.Code != 404 {
		t.Fatalf("other user delete: http=%d code=%d", c, r.Code)
	}

	// 更新
	code, r = doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		`{"name":"alarm2","prompt":"x","model_id":1,"timeout_minutes":10,"repeat_type":"hourly","repeat_every":"3"}`)
	if code != 200 || r.Code != 200 {
		t.Fatalf("update: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	updated := r.Data.(map[string]any)["scheduled_task"].(map[string]any)
	if updated["repeat_type"] != "hourly" || updated["repeat_every"] != "3" {
		t.Fatalf("update not applied: %v", updated)
	}

	// 启停
	code, r = doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/enabled", `{"enabled":false}`)
	if code != 200 || r.Code != 200 {
		t.Fatalf("disable: http=%d code=%d", code, r.Code)
	}
	if v := r.Data.(map[string]any)["scheduled_task"].(map[string]any)["enabled"]; v != float64(0) {
		t.Fatalf("disable not applied: %v", v)
	}
	// 停用清理：pending exec 与预创建 planning 任务一并物理删除（不会再跑，不留死任务）。
	if n := schedExecCount(t, id, "pending"); n != 0 {
		t.Fatalf("停用后该定义不应再有 pending，实际 %d 条", n)
	}
	if rows := schedTasksBySched(t, id); len(rows) != 0 {
		t.Fatalf("停用后预创建 planning 任务应被删除，实际 %+v", rows)
	}

	// 删除
	if c, _ := doSched(t, dev, "DELETE", "/api/scheduled-tasks/"+id, ""); c != 200 {
		t.Fatalf("delete: http=%d", c)
	}
	if c, r := doSched(t, dev, "GET", "/api/scheduled-tasks/"+id, ""); r.Code != 404 {
		t.Fatalf("after delete get: http=%d code=%d", c, r.Code)
	}
}

func TestScheduledTasksModelParams(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)

	// 新建带参数：库里列值与详情回读一致（原文落库）
	body := `{"name":"mp","prompt":"p","model_id":1,"model_params":"{\"temperature\":0.9,\"reasoning\":\"high\"}",` +
		`"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`
	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", body)
	if code != 200 || r.Code != 200 {
		t.Fatalf("create with params: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	task := r.Data.(map[string]any)["scheduled_task"].(map[string]any)
	id, _ := task["id"].(string)
	const want = `{"temperature":0.9,"reasoning":"high"}`
	if task["model_params"] != want {
		t.Fatalf("create model_params = %v, want %s", task["model_params"], want)
	}

	// 编辑改参数 + 改回空串（= 跟随全局默认）
	code, r = doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		`{"name":"mp","prompt":"p","model_id":1,"model_params":"{\"temperature\":0.5}","timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`)
	if code != 200 || r.Code != 200 {
		t.Fatalf("update params: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	if v := r.Data.(map[string]any)["scheduled_task"].(map[string]any)["model_params"]; v != `{"temperature":0.5}` {
		t.Fatalf("update model_params = %v", v)
	}

	// 端到端：库里存的参数在执行侧真的生效（schedSel 得到偏离默认的值）
	def, err := schedLoadDef(id)
	if err != nil {
		t.Fatalf("schedLoadDef: %v", err)
	}
	spec := schedSelPatch(def.ModelParams)
	if spec == nil {
		t.Fatal("schedSelPatch from stored def: nil")
	}
	var defaults chatParam
	defaults.Load(cf.DB())
	sel := resolveChatParams(defaults, chatParam{}, spec)
	if sel.Temperature != 0.5 {
		t.Fatalf("stored params not effective: %+v", sel)
	}

	// 改回空串（= 跟随全局默认）
	code, r = doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		`{"name":"mp","prompt":"p","model_id":1,"model_params":"","timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`)
	if code != 200 || r.Code != 200 {
		t.Fatalf("update empty params: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	if v := r.Data.(map[string]any)["scheduled_task"].(map[string]any)["model_params"]; v != "" {
		t.Fatalf("update empty model_params = %v", v)
	}

	// 非法 JSON → 400，不静默清空
	code, r = doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		`{"name":"mp","prompt":"p","model_id":1,"model_params":"{temperature:0.5}","timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`)
	if r.Code != 400 {
		t.Fatalf("bad json params: http=%d code=%d", code, r.Code)
	}
}

func TestScheduledTasksValidation(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	cases := []struct {
		name string
		body string
	}{
		{"empty name", `{"name":"","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:00"}`},
		{"bad timeout", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":0,"repeat_type":"daily","time_of_day":"08:00"}`},
		{"missing model", `{"name":"n","prompt":"p","timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:00"}`},
		{"bad model", `{"name":"n","prompt":"p","model_id":999,"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:00"}`},
		{"bad repeat", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"minutely"}`},
		{"hourly range", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"hourly","repeat_every":"25"}`},
		{"weekly range", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"weekly","repeat_every":"0,3"}`},
		{"monthly range", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"monthly","repeat_every":"32"}`},
		{"missing tod", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"daily"}`},
		{"missing once_at", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"once"}`},
		{"bad once_at", `{"name":"n","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"once","once_at":"not-a-time"}`},
	}
	for _, c := range cases {
		if code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", c.body); r.Code != 400 {
			t.Fatalf("%s: expected 400, got http=%d code=%d mesg=%s", c.name, code, r.Code, r.Mesg)
		}
	}
	// once 合法：本地时间转 UTC 存储
	body := `{"name":"once","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"once","once_at":"2030-01-02 08:00"}`
	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", body)
	if code != 200 || r.Code != 200 {
		t.Fatalf("once create: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	row := dbop.QueryRow(cf.DB(), `SELECT once_at FROM scheduled_tasks WHERE name='once'`)
	got := row.Int("once_at")
	// 本地 2030-01-02 08:00 换算成 unix 秒（UTC）落库
	want := time.Date(2030, 1, 2, 8, 0, 0, 0, time.Local).Unix()
	if got != want {
		t.Fatalf("once_at 应为 %d，实际 %d", want, got)
	}
}

func TestScheduleExecList(t *testing.T) {
	_, dev, dev2 := setupSchedEnv(t)

	// 建一条定义，插入两条执行记录；随后删除定义制造孤儿记录（外键无级联删除）
	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", schedCreateBody("hist"))
	if code != 200 || r.Code != 200 {
		t.Fatalf("create: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	id := r.Data.(map[string]any)["scheduled_task"].(map[string]any)["id"].(string)
	// 周期定义保存后会自动预生成一条 pending（schedOnSaved）及其预创建任务；本用例只关心
	// 下面手工插入的三条记录，先把自动生成的那条清掉，保证计数与倒序断言确定。
	schedDeletePendingExecs(id)
	t1 := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix()
	t2 := time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC).Unix()
	t3 := time.Date(2025, 1, 3, 0, 0, 0, 0, time.UTC).Unix()
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id, scheduled_at, task_id, session_id, status)
	    VALUES (?, ?, 't1', 's1', 'done')`, id, t1)
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id, scheduled_at, status)
	    VALUES (?, ?, 'pending')`, id, t2)
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id, scheduled_at, task_id, session_id, status)
	    VALUES (?, ?, 't2', 's2', 'running')`, id, t3)

	// 列表：应含三条，定义名关联正确，倒序
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks/execs", "")
	if code != 200 || r.Code != 200 {
		t.Fatalf("list execs: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	list := r.Data.(map[string]any)["schedule_execs"].([]any)
	if len(list) != 3 {
		t.Fatalf("expect 3 execs, got %d", len(list))
	}
	first := list[0].(map[string]any) // scheduled_at 倒序 → 01-03 在前
	if first["schedule_name"] != "hist" || first["status"] != "running" {
		t.Fatalf("first record wrong: %v", first)
	}
	second := list[1].(map[string]any)
	if second["schedule_name"] != "hist" || second["status"] != "pending" {
		t.Fatalf("second record wrong: %v", second)
	}

	// 用户隔离：另一用户看不到（删除定义前检查，无主记录对谁都不可见）
	code, r = doSched(t, dev2, "GET", "/api/scheduled-tasks/execs", "")
	list = r.Data.(map[string]any)["schedule_execs"].([]any)
	if len(list) != 0 {
		t.Fatalf("other user should see none, got %d", len(list))
	}

	// 按 schedule_id 过滤
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks/execs?schedule_id="+id, "")
	list = r.Data.(map[string]any)["schedule_execs"].([]any)
	if len(list) != 3 {
		t.Fatalf("filter by schedule_id: %d", len(list))
	}

	// 删除定义后：pending（未跑）与 done（已跑完）的执行记录删除，running（正在跑）保留；
	// 无主记录（定义已删）对谁都不可见，留在库里等 TTL 回收
	code, _ = doSched(t, dev, "DELETE", "/api/scheduled-tasks/"+id, "")
	if code != 200 {
		t.Fatalf("delete def: %d", code)
	}
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks/execs", "")
	list = r.Data.(map[string]any)["schedule_execs"].([]any)
	if len(list) != 0 {
		t.Fatalf("删定义后无主记录不应展示，got %d", len(list))
	}

	// 只读：无写接口（路由层面仅注册 GET）
}

// schedExecCount 数该定义某状态的执行记录条数。
func schedExecCount(t *testing.T, schedID, status string) int {
	t.Helper()
	rec := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS n FROM schedule_exec WHERE schedule_id=? AND status=?`,
		schedID, status)
	return int(rec.Int("n"))
}

// schedTasksBySched 取该定义下的占位任务行（按创建顺序）。
func schedTasksBySched(t *testing.T, schedID string) []dbop.Record {
	t.Helper()
	return dbop.FetchRows(dbop.Query(tasksStore.DB(),
		`SELECT task_id,status,description,status_reason FROM tasks WHERE sched_id=? ORDER BY rowid`, schedID))
}

// schedOnceBody 生成一次性定义的表单 JSON，触发时刻为 now+after（本地时区格式）。
func schedOnceBody(name, prompt string, after time.Duration) string {
	at := time.Now().Add(after).Format("2006-01-02 15:04")
	return fmt.Sprintf(`{"name":%q,"prompt":%q,"model_id":1,"timeout_minutes":5,"repeat_type":"once","once_at":%q}`,
		name, prompt, at)
}

// schedCreateOnce 新建一条一次性定义并返回 ID。
func schedCreateOnce(t *testing.T, dev, name string, after time.Duration) string {
	t.Helper()
	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks", schedOnceBody(name, "检查服务是否存活", after))
	if code != 200 || r.Code != 200 {
		t.Fatalf("create once: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	return r.Data.(map[string]any)["scheduled_task"].(map[string]any)["id"].(string)
}

// TestScheduledOnceCreateLinking 保存一次性定义预生成唯一一条 pending 执行记录
// （时刻与 once_at 一致），并立即立项 planning 态真实任务且回写 exec.task_id。
func TestScheduledOnceCreateLinking(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	id := schedCreateOnce(t, dev, "once-create", 2*time.Minute)

	if n := schedExecCount(t, id, "pending"); n != 1 {
		t.Fatalf("新建定义应预生成 1 条 pending, got %d", n)
	}
	got := dbop.QueryRow(cf.DB(), `SELECT scheduled_at FROM schedule_exec WHERE schedule_id=?`, id).Int("scheduled_at")
	want := dbop.QueryRow(cf.DB(), `SELECT once_at FROM scheduled_tasks WHERE id=?`, id).Int("once_at")
	if got != want {
		t.Fatalf("pending 时刻应与 once_at 一致: %d vs %d", got, want)
	}
	rows := schedTasksBySched(t, id)
	if len(rows) != 1 {
		t.Fatalf("保存定义应立项 1 条预创建任务, got %d 条", len(rows))
	}
	if rows[0].Str("status") != "planning" {
		t.Fatalf("预创建任务应为 planning 态, got %q", rows[0].Str("status"))
	}
	execTask := dbop.QueryRow(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=?`, id).Str("task_id")
	if execTask == "" || execTask != rows[0].Str("task_id") {
		t.Fatalf("exec.task_id 应回写为预创建任务 id: exec=%q task=%q", execTask, rows[0].Str("task_id"))
	}
}

// TestScheduledOnceUpdateLinking 未触发的一次性定义可编辑：pending 重建为新时刻，
// 旧预创建任务被物理删除，重新立项一条新的 planning 任务并回写 task_id。
func TestScheduledOnceUpdateLinking(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	id := schedCreateOnce(t, dev, "once-update", 2*time.Minute)
	oldTaskID := dbop.QueryRow(cf.DB(), `SELECT task_id FROM schedule_exec WHERE schedule_id=?`, id).Str("task_id")

	code, r := doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		schedOnceBody("once-update2", "看日志", 5*time.Minute))
	if code != 200 || r.Code != 200 {
		t.Fatalf("update: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	if n := schedExecCount(t, id, "pending"); n != 1 {
		t.Fatalf("编辑后每定义仍只应有一条 pending, got %d", n)
	}
	got := dbop.QueryRow(cf.DB(), `SELECT scheduled_at FROM schedule_exec WHERE schedule_id=?`, id).Int("scheduled_at")
	want := dbop.QueryRow(cf.DB(), `SELECT once_at FROM scheduled_tasks WHERE id=?`, id).Int("once_at")
	if got != want {
		t.Fatalf("pending 应按新 once_at 重建: %d vs %d", got, want)
	}
	rows := schedTasksBySched(t, id)
	if len(rows) != 1 {
		t.Fatalf("编辑后应恰好 1 条预创建任务（旧删新建）, got %d 条", len(rows))
	}
	if rows[0].Str("task_id") == oldTaskID || oldTaskID == "" {
		t.Fatalf("旧预创建任务应被物理删除并重新立项: old=%q rows=%+v", oldTaskID, rows)
	}
	if rows[0].Str("status") != "planning" {
		t.Fatalf("新预创建任务应为 planning 态, got %q", rows[0].Str("status"))
	}
}

// TestScheduledOnceEditRejectedAfterFire 已触发过的一次性定义拒绝编辑，库内定义保持不变。
func TestScheduledOnceEditRejectedAfterFire(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	id := schedCreateOnce(t, dev, "once-fired", 2*time.Minute)
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='done' WHERE schedule_id=?`, id)

	httpCode, r := doSched(t, dev, "POST", "/api/scheduled-tasks/"+id+"/update",
		schedOnceBody("renamed", "x", 10*time.Minute))
	if r.Code != 400 {
		t.Fatalf("已触发的 once 编辑应被拒: http=%d code=%d", httpCode, r.Code)
	}
	if !strings.Contains(r.Mesg, "已触发") {
		t.Fatalf("错误信息应说明已触发: %q", r.Mesg)
	}
	if name := dbop.QueryRow(cf.DB(), `SELECT name FROM scheduled_tasks WHERE id=?`, id).Str("name"); name != "once-fired" {
		t.Fatalf("被拒的编辑不得改库, got %q", name)
	}
}

// TestScheduledDeleteLinking 删除定义：该定义名下执行记录（已跑/未跑）全部删除 —— 闹钟都没了，记录无意义；
// 不存在预建占位，也不产生或改动任何 task（S24 口径）。
func TestScheduledDeleteLinking(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	id := schedCreateOnce(t, dev, "once-del", 2*time.Minute)
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id,scheduled_at,status)
	    VALUES (?,?,'done')`, id, time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC).Unix())

	if code, r := doSched(t, dev, "DELETE", "/api/scheduled-tasks/"+id, ""); code != 200 || r.Code != 200 {
		t.Fatalf("delete: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	if n := schedExecCount(t, id, "pending"); n != 0 {
		t.Fatalf("未触发的记录应随定义清掉, got %d", n)
	}
	if n := schedExecCount(t, id, "done"); n != 0 {
		t.Fatalf("已执行记录也应随定义删除, got %d", n)
	}
	if rows := schedTasksBySched(t, id); len(rows) != 0 {
		t.Fatalf("删除定义不应产生或改动任何 task, got %+v", rows)
	}
}

// schedListByID 从列表响应里取指定定义行。
func schedListByID(t *testing.T, r *goup.Reply, id string) map[string]any {
	t.Helper()
	list, _ := r.Data.(map[string]any)["scheduled_tasks"].([]any)
	for _, it := range list {
		if m, ok := it.(map[string]any); ok && m["id"] == id {
			return m
		}
	}
	t.Fatalf("列表里没有定义 %s", id)
	return nil
}

// assertSchedSummary 校验一条定义行的下一次触发与上一次执行摘要。
func assertSchedSummary(t *testing.T, row map[string]any, next, lastAt float64, lastStatus, taskID, taskStatus, class string) {
	t.Helper()
	got := []any{row["next_at"], row["last_at"], row["last_status"], row["last_task_id"],
		row["last_task_status"], row["last_result_class"]}
	want := []any{next, lastAt, lastStatus, taskID, taskStatus, class}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("第 %d 个字段不符: got %v want %v（整行: %v）", i, got[i], want[i], row)
		}
	}
}

// TestScheduledListSummary 列表与详情返回下一次触发与上一次执行摘要：
// pending 时刻来自 schedule_exec，上一次执行的 task 终态/结果色来自 tasks.db（跨库按 task_id 拼装），
// 多定义之间不串号，从未执行过的定义摘要为空。
func TestScheduledListSummary(t *testing.T) {
	_, dev, _ := setupSchedEnv(t)
	id := schedCreateOnce(t, dev, "once-summary", 2*time.Minute)
	id2 := schedCreateOnce(t, dev, "once-other", 5*time.Minute)

	code, r := doSched(t, dev, "GET", "/api/scheduled-tasks", "")
	if code != 200 || r.Code != 200 {
		t.Fatalf("list: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	// 未执行过：next_at = once_at，上一次执行摘要全空。
	onceAt := dbop.QueryRow(cf.DB(), `SELECT once_at FROM scheduled_tasks WHERE id=?`, id).Int("once_at")
	if onceAt == 0 {
		t.Fatal("once_at 未落库")
	}
	assertSchedSummary(t, schedListByID(t, r, id), float64(onceAt), 0, "", "", "", "")
	id2OnceAt := dbop.QueryRow(cf.DB(), `SELECT once_at FROM scheduled_tasks WHERE id=?`, id2).Int("once_at")
	assertSchedSummary(t, schedListByID(t, r, id2), float64(id2OnceAt), 0, "", "", "", "")

	// 脏数据：同一定义多出一条更早的 pending，下一次触发取最早一条。
	early := time.Unix(onceAt, 0).Add(-time.Minute).Unix()
	dbop.Exec(cf.DB(), `INSERT INTO schedule_exec (schedule_id,scheduled_at,status) VALUES (?,?,'pending')`, id, early)
	_, r = doSched(t, dev, "GET", "/api/scheduled-tasks", "")
	assertSchedSummary(t, schedListByID(t, r, id), float64(early), 0, "", "", "", "")
	dbop.Exec(cf.DB(), `DELETE FROM schedule_exec WHERE schedule_id=? AND scheduled_at=?`, id, early)

	// 跑完一轮：执行记录置 done、执行 task 置终态 done 并写结果色
	//（触发时立项，保存不建 task，这里直接建一条执行 task 作 fixture）。
	taskID, err := tasksStore.CreateScheduledTask(id, "once-summary", "检查服务是否存活", "")
	if err != nil {
		t.Fatalf("建执行 task: %v", err)
	}
	dbop.Exec(cf.DB(), `UPDATE schedule_exec SET status='done', task_id=?, session_id='sid-summary' WHERE schedule_id=?`, taskID, id)
	if err := tasksStore.SetStatus(taskID, task.StatusDone, ""); err != nil {
		t.Fatalf("置终态: %v", err)
	}
	if err := tasksStore.SetResultClass(taskID, task.ResultClassGreen); err != nil {
		t.Fatalf("写结果色: %v", err)
	}

	_, r = doSched(t, dev, "GET", "/api/scheduled-tasks", "")
	doneAt := dbop.QueryRow(cf.DB(),
		`SELECT scheduled_at FROM schedule_exec WHERE schedule_id=? AND status='done'`, id).Int("scheduled_at")
	row := schedListByID(t, r, id)
	assertSchedSummary(t, row, 0, float64(doneAt), "done", taskID, task.StatusDone, task.ResultClassGreen)
	// 另一条定义不受影响（摘要不串号）。
	assertSchedSummary(t, schedListByID(t, r, id2), float64(id2OnceAt), 0, "", "", "", "")

	// 详情同样带摘要。
	code, r = doSched(t, dev, "GET", "/api/scheduled-tasks/"+id, "")
	if code != 200 || r.Code != 200 {
		t.Fatalf("detail: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	detail := r.Data.(map[string]any)["scheduled_task"].(map[string]any)
	assertSchedSummary(t, detail, 0, float64(doneAt), "done", taskID, task.StatusDone, task.ResultClassGreen)

	// 结果色未写（空串）时如实回空串，前端按实心红展示，不在接口层伪造颜色。
	if err := tasksStore.SetResultClass(taskID, ""); err != nil {
		t.Fatalf("清空结果色: %v", err)
	}
	_, r = doSched(t, dev, "GET", "/api/scheduled-tasks", "")
	assertSchedSummary(t, schedListByID(t, r, id), 0, float64(doneAt), "done", taskID, task.StatusDone, "")
}

// TestScheduledTasksVisibility is_public 可见性与归属：私有仅创建者（及管理员）可见，
// 公共所有人可见；is_owner 标志供前端判定只读。
func TestScheduledTasksVisibility(t *testing.T) {
	_, dev, dev2 := setupSchedEnv(t)
	// 第三个普通用户，用于验证"其他普通用户只读公共任务"
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, 0, ?)`,
		"schedthird", "x", "SchedThird")
	uid3 := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login='schedthird'").Uint("id")
	loginCache.Store(uid3, "schedthird")
	dev3 := bindTestDevice(t, uid3)

	// dev2 创建私有任务（默认）
	code, r := doSched(t, dev2, "POST", "/api/scheduled-tasks", schedCreateBody("priv"))
	if code != 200 || r.Code != 200 {
		t.Fatalf("create private: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	priv := r.Data.(map[string]any)["scheduled_task"].(map[string]any)
	if priv["is_public"] != float64(0) {
		t.Fatalf("默认应私有: %v", priv["is_public"])
	}
	privID, _ := priv["id"].(string)

	// dev2 创建公共任务
	body := fmt.Sprintf(`{"name":"pub","prompt":"p","model_id":1,"timeout_minutes":5,` +
		`"repeat_type":"daily","time_of_day":"08:30","is_public":true}`)
	code, r = doSched(t, dev2, "POST", "/api/scheduled-tasks", body)
	if code != 200 || r.Code != 200 {
		t.Fatalf("create public: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	pub := r.Data.(map[string]any)["scheduled_task"].(map[string]any)
	if pub["is_public"] != float64(1) {
		t.Fatalf("is_public 未落库: %v", pub["is_public"])
	}
	pubID, _ := pub["id"].(string)

	// 列表：创建者看到两条且 is_owner=true
	_, r = doSched(t, dev2, "GET", "/api/scheduled-tasks", "")
	list := r.Data.(map[string]any)["scheduled_tasks"].([]any)
	if len(list) != 2 {
		t.Fatalf("创建者列表应 2 条，实际 %d", len(list))
	}
	for _, it := range list {
		m := it.(map[string]any)
		if m["is_owner"] != true {
			t.Fatalf("创建者 is_owner 应 true: %v", m)
		}
	}

	// 管理员看到全部（含他人私有），is_owner=false
	_, r = doSched(t, dev, "GET", "/api/scheduled-tasks", "")
	list = r.Data.(map[string]any)["scheduled_tasks"].([]any)
	if len(list) != 2 {
		t.Fatalf("管理员列表应 2 条，实际 %d", len(list))
	}
	for _, it := range list {
		if it.(map[string]any)["is_owner"] != false {
			t.Fatalf("管理员 is_owner 应 false: %v", it)
		}
	}

	// 其他普通用户：只看到公共任务
	_, r = doSched(t, dev3, "GET", "/api/scheduled-tasks", "")
	list = r.Data.(map[string]any)["scheduled_tasks"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "pub" {
		t.Fatalf("普通用户只应看到公共任务: %v", list)
	}

	// 详情：他人私有 404，公共可读
	if c, rr := doSched(t, dev3, "GET", "/api/scheduled-tasks/"+privID, ""); rr.Code != 404 {
		t.Fatalf("他人私有详情应 404: code=%d", c)
	}
	if c, rr := doSched(t, dev3, "GET", "/api/scheduled-tasks/"+pubID, ""); rr.Code != 200 {
		t.Fatalf("公共详情应可读: http=%d code=%d", c, rr.Code)
	}

	// 写操作隔离：非创建者不能改/删公共任务
	if _, rr := doSched(t, dev3, "POST", "/api/scheduled-tasks/"+pubID+"/update",
		`{"name":"hack","prompt":"x","model_id":1,"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30"}`); rr.Code != 404 {
		t.Fatalf("他人改公共任务应 404: %d", rr.Code)
	}
	if _, rr := doSched(t, dev3, "DELETE", "/api/scheduled-tasks/"+pubID, ""); rr.Code != 404 {
		t.Fatalf("他人删公共任务应 404: %d", rr.Code)
	}

	// 更新：公共改回私有
	code, r = doSched(t, dev2, "POST", "/api/scheduled-tasks/"+pubID+"/update",
		`{"name":"pub","prompt":"p","model_id":1,"timeout_minutes":5,"repeat_type":"daily","time_of_day":"08:30","is_public":false}`)
	if code != 200 || r.Code != 200 {
		t.Fatalf("update: http=%d code=%d mesg=%s", code, r.Code, r.Mesg)
	}
	if v := r.Data.(map[string]any)["scheduled_task"].(map[string]any)["is_public"]; v != float64(0) {
		t.Fatalf("update is_public 未生效: %v", v)
	}
}

// TestParseLocalTime 直接覆盖 parseLocalTime：RFC3339 与 'YYYY-MM-DD HH:MM'
// （本地时区、秒缺省 0）两种合法输入，以及空串/乱串报错。
func TestParseLocalTime(t *testing.T) {
	if got, err := parseLocalTime("2030-01-02T08:00:00Z"); err != nil || got.Unix() != time.Date(2030, 1, 2, 8, 0, 0, 0, time.UTC).Unix() {
		t.Errorf("RFC3339 解析异常: got=%v err=%v", got, err)
	}
	if got, err := parseLocalTime("2030-01-02 08:00"); err != nil || got.Unix() != time.Date(2030, 1, 2, 8, 0, 0, 0, time.Local).Unix() {
		t.Errorf("YYYY-MM-DD HH:MM 解析异常: got=%v err=%v", got, err)
	}
	for _, in := range []string{"", "not-a-time"} {
		if got, err := parseLocalTime(in); err == nil {
			t.Errorf("parseLocalTime(%q) 应报错，实际返回 %v", in, got)
		}
	}
}
