package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// TestPrefLoadRebuildOnRedirectE2E 全链路：第一轮 mock 同时返回 pref_load 与 task_next_step，
// 真实工具执行写 pref_skill.idx 并触发 acc.Redirect（置 needRebuild）；下一轮请求组装时
// sysAug 消费标志 → rebuildLoadCtx 读 idx 重建 ctx → renderLoadedCtx 把正文拼进 system。
// 不依赖 batch hook，验证切换点重建走的是现有 SystemPromptAugmenter 路径。
func TestPrefLoadRebuildOnRedirectE2E(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(13010, tmp)
	register()
	login := "alice"
	sid := "sess-rebuild-e2e"
	dbop.Exec(cf.DB(), `INSERT INTO pref (login, name, title, body) VALUES
		('alice', 'style', '写作风格', '简洁优先正文')`)

	// 建任务 + 计划 + 开工，使 task_next_step 能触发 Redirect
	store, err := task.Open(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	ts0 := task.Tools(store, nil, &task.SessionCtx{Workdir: "/tmp", WorkdirValidator: func(string) error { return nil }})
	m := execTaskTool(t, ts0, "task_new", `{"workdir":"/tmp","title":"e2e-rebuild","description":"重建描述"}`)
	var r struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(m), &r); err != nil || r.TaskID == "" {
		t.Fatalf("task_new 失败: %s", m)
	}
	execTaskTool(t, ts0, "task_plan", `{"task_id":"`+r.TaskID+`","steps":[{"title":"s1","description":"d1"}]}`)
	execTaskTool(t, ts0, "task_next_step", `{"task_id":"`+r.TaskID+`"}`)

	// load 只写 idx、不写 ctx：断言切换前 ctx 不存在
	if _, err := os.Stat(loadCtxPath(login, sid)); !os.IsNotExist(err) {
		t.Fatalf("切换前不应有 pref_skill.ctx: %v", err)
	}

	var mu sync.Mutex
	callCount := 0
	var secondSystem string
	mockResp := func(msg any, finish string) string {
		buf, _ := json.Marshal(map[string]any{
			"id": "t", "created": time.Now().Unix(), "model": "gpt-4",
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finish}},
		})
		return string(buf)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		callCount++
		if callCount == 1 {
			w.Write([]byte(mockResp(map[string]any{
				"role": "assistant",
				"tool_calls": []map[string]any{
					{"id": "call_load", "type": "function", "function": map[string]any{
						"name": "pref_load", "arguments": `{"name":"style"}`,
					}},
					{"id": "call_step", "type": "function", "function": map[string]any{
						"name": "task_next_step", "arguments": `{"task_id":"` + r.TaskID + `","prev_status":2,"prev_result":"ok"}`,
					}},
				},
			}, "tool_calls")))
			return
		}
		var parsed struct {
			Messages []struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(req.Body).Decode(&parsed)
		for _, msg := range parsed.Messages {
			if msg.Role != "system" {
				continue
			}
			var text string
			if json.Unmarshal(msg.Content, &text) == nil {
				secondSystem = text
			}
		}
		w.Write([]byte(mockResp(map[string]any{
			"role": "assistant", "content": []map[string]any{{"type": "text", "text": "done"}},
		}, "stop")))
	}))
	defer server.Close()

	hm, err := history.Memory()
	if err != nil {
		t.Fatal(err)
	}
	client, err := openai.New("test-key", server.URL, openai.WithHistoryManager(hm))
	if err != nil {
		t.Fatal(err)
	}
	acc := newToolCallAccum(client, "静态系统提示词", "")
	client.SetModel("gpt-4")
	tools := task.Tools(store, acc, nil)
	tools = append(tools, newLoadPrefTool(login, sid))
	client.SetTools(tools...)
	// 镜像 aux_chat 的 sysAug：消费重建标志 → 重建 ctx → 拼入正文区
	client.SetSystemPromptAugmenter(func(s string) string {
		if acc.consumeRebuild() {
			if err := rebuildLoadCtx(login, "", sid); err != nil {
				s += "\n\n⚠ 重建失败"
			}
		}
		if seg := renderLoadedCtx(login, sid); seg != "" {
			return s + seg
		}
		return s
	})
	client.SetToolCallCallback(makeToolCallCallback(newSessionSink(sid), acc))

	if _, err := client.Emit(context.Background(), openai.UserText("go")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if callCount != 2 {
		t.Fatalf("expected 2 API calls, got %d", callCount)
	}
	if !strings.Contains(secondSystem, "静态系统提示词") {
		t.Fatalf("system 缺静态提示词: %q", secondSystem)
	}
	if !strings.Contains(secondSystem, "## 已装载 skill / pref 正文") ||
		!strings.Contains(secondSystem, "简洁优先正文") {
		t.Fatalf("切换后 system 应含重建出的 pref 正文: %q", secondSystem)
	}
}

// T-7（关联 C-1）：load 后不经 Redirect 直接 Finalize 收尾的压缩点场景。
// 复现机制：load 只写 idx（ctx 不存在）→ Finalize 挂起终态 system → 落盘点重建 ctx
// （aux_chat.go 终态落盘处已加，本测试镜像该调用）→ 下一轮 renderLoadedCtx 应读到正文。
// 若落盘点漏掉重建，ctx 始终不存在，正文静默丢失——本测试即守此回归。
func TestFinalizePointRebuildsLoadedCtx(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(13011, tmp)
	register()
	login, sid := "alice", "sess-finalize-rebuild"
	dbop.Exec(cf.DB(), `INSERT INTO pref (login, name, title, body) VALUES
		('alice', 'style', '写作风格', '简洁优先正文')`)

	// 1) load 成功：正文随工具返回，只写 idx，不写 ctx
	prefTool := newLoadPrefTool(login, sid)
	out := loadExec(t, prefTool, loadPrefArgs{Name: "style"})
	if body, _ := out["body"].(string); body != "简洁优先正文" {
		t.Fatalf("load 响应缺正文: %v", out)
	}
	if _, err := os.Stat(loadCtxPath(login, sid)); !os.IsNotExist(err) {
		t.Fatalf("load 后不应有 ctx: %v", err)
	}

	// 2) 终态收尾：Finalize 挂起终态 system（无 Redirect，needRebuild 未置位）
	acc := newToolCallAccum(nil, "SYS", filepath.Join(userDataDir(login), sid))
	if err := acc.Finalize("## 任务已完结"); err != nil {
		t.Fatal(err)
	}
	if acc.consumeRebuild() {
		t.Fatal("无 Redirect 时不应置 needRebuild")
	}
	if pend := acc.TakePendingFinalize(); pend == "" {
		t.Fatal("Finalize 应挂起终态段落")
	}

	// 3) 落盘点重建（aux_chat.go 终态落盘处的行为）：ctx 应从 idx 重建出正文
	if err := rebuildLoadCtx(login, "", sid); err != nil {
		t.Fatal(err)
	}
	seg := renderLoadedCtx(login, sid)
	if !strings.Contains(seg, "## 已装载 skill / pref 正文") ||
		!strings.Contains(seg, "简洁优先正文") {
		t.Fatalf("终态落盘重建后正文区应含正文: %q", seg)
	}
}
