package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"bty/task"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
	"go.xrfang.cn/openai/tool"
)

// execTaskTool serve 测试辅助：按名称执行工具，返回首个 text part。
func execTaskTool(t *testing.T, ts []*tool.Tool, name, args string) string {
	t.Helper()
	for _, tl := range ts {
		if tl.Name() == name {
			parts, err := tl.Exec(context.Background(), args)
			if err != nil {
				t.Fatal(err)
			}
			return parts[0].Text
		}
	}
	t.Fatalf("tool not found: %s", name)
	return ""
}

// TestTaskNextStepRedirectE2E 全链路：mock vendor 返回 task_next_step 工具调用，
// 真实 task 工具执行 → acc.Redirect → client.Redirect；第二轮请求只含
// 新 system（静态提示词+任务段落）+ agent（转 user），工具结果被丢弃。
// 同时挂 UserMessageAugmenter，回归验证重定向 agent 消息会被增广（openai v0.64.0 起 usrAug 覆盖 agent 角色）。
func TestTaskNextStepRedirectE2E(t *testing.T) {
	store, err := task.Open(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	// 建任务 + 计划 + 开工（步骤转执行中）
	ts0 := task.Tools(store, nil, &task.SessionCtx{Workdir: "/tmp", WorkdirValidator: func(string) error { return nil }})
	m := execTaskTool(t, ts0, "task_new",
		`{"workdir":"/tmp","title":"e2e","description":"e2e 描述"}`)
	var r struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(m), &r); err != nil || r.TaskID == "" {
		t.Fatalf("task_new 失败: %s", m)
	}
	execTaskTool(t, ts0, "task_plan", `{"task_id":"`+r.TaskID+`","steps":[
		{"title":"步骤一","description":"d1"},{"title":"步骤二","description":"d2"}]}`)
	execTaskTool(t, ts0, "task_next_step", `{"task_id":"`+r.TaskID+`"}`)

	var mu sync.Mutex
	callCount := 0
	var secondRoles []string
	var secondSystem, secondUser string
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
				"tool_calls": []map[string]any{{
					"id": "call_1", "type": "function",
					"function": map[string]any{
						"name": "task_next_step",
						"arguments": `{"task_id":"` + r.TaskID +
							`","prev_status":2,"prev_result":"ok"}`,
					},
				}},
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
			secondRoles = append(secondRoles, msg.Role)
			// content 单文本 part 时为纯字符串，多 part 时为数组
			var text string
			if json.Unmarshal(msg.Content, &text) == nil {
				switch msg.Role {
				case "system":
					secondSystem = text
				case "user":
					secondUser = text
				}
			}
		}
		w.Write([]byte(mockResp(map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": "done"}},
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
	client.SetTools(task.Tools(store, acc, nil)...)
	client.SetUserMessageAugmenter(func(msg string) string {
		// 固定前缀模拟 aux_chat 注入动态 chatCtx 的行为
		return "AUG-CTX:" + msg
	})
	client.SetToolCallCallback(makeToolCallCallback(newSessionSink("sid-e2e-redir"), acc))

	if _, err := client.Emit(context.Background(), openai.UserText("go")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if callCount != 2 {
		t.Fatalf("expected 2 API calls, got %d", callCount)
	}
	// 第二轮：新 system + agent 转 user，无 tool 结果
	joined := strings.Join(secondRoles, ",")
	if !strings.Contains(joined, "system") || !strings.Contains(joined, "user") ||
		strings.Contains(joined, "tool") || strings.Contains(joined, "agent") {
		t.Fatalf("第二轮消息角色错误: %v", secondRoles)
	}
	if !strings.Contains(secondSystem, "静态系统提示词") ||
		!strings.Contains(secondSystem, "e2e 描述") ||
		!strings.Contains(secondSystem, "【当前】步骤二") {
		t.Fatalf("system 缺静态提示词或任务全景: %q roles=%v user=%q", secondSystem, secondRoles, secondUser)
	}
	if !strings.Contains(secondUser, "任务进度") {
		t.Fatalf("user 缺任务进度段: %q", secondUser)
	}
	// 回归断言：重定向 agent 消息经过 UserMessageAugmenter 增广，前缀在最前
	if !strings.HasPrefix(secondUser, "AUG-CTX:") {
		t.Fatalf("user 消息未经 UserMessageAugmenter 增广: %q", secondUser)
	}
}

// TestTaskUpdateTerminalFinalizeE2E 全链路：mock vendor 返回 task_update(status=abandoned)，
// 真实 task 工具执行 → acc.Finalize 挂起完结段落；本回合内工具结果与 tool_calls 正常配对
// （不再插孤儿 system），runChat 在 Emit 返回后把段落落盘到历史尾部，成为下一轮 procHistory 压缩点。
func TestTaskUpdateTerminalFinalizeE2E(t *testing.T) {
	store, err := task.Open(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ts0 := task.Tools(store, nil, &task.SessionCtx{Workdir: "/tmp", WorkdirValidator: func(string) error { return nil }})
	m := execTaskTool(t, ts0, "task_new",
		`{"workdir":"/tmp","title":"e2e-term","description":"终态描述"}`)
	var r struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(m), &r); err != nil || r.TaskID == "" {
		t.Fatalf("task_new 失败: %s", m)
	}
	execTaskTool(t, ts0, "task_plan", `{"task_id":"`+r.TaskID+`","steps":[{"title":"s1","description":"d1"}]}`)
	execTaskTool(t, ts0, "task_next_step", `{"task_id":"`+r.TaskID+`"}`)

	var mu sync.Mutex
	callCount := 0
	var secondRoles []string
	var nextRoles []string
	var nextSystem string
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
				"tool_calls": []map[string]any{{
					"id": "call_1", "type": "function",
					"function": map[string]any{
						"name":      "task_update",
						"arguments": `{"task_id":"` + r.TaskID + `","status":"abandoned","reason":"不再需要"}`,
					},
				}},
			}, "tool_calls")))
			return
		}
		var parsed struct {
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(req.Body).Decode(&parsed)
		if callCount == 2 {
			for _, msg := range parsed.Messages {
				secondRoles = append(secondRoles, msg.Role)
			}
		} else {
			for _, msg := range parsed.Messages {
				nextRoles = append(nextRoles, msg.Role)
				if msg.Role == "system" {
					nextSystem = msg.Text
				}
			}
		}
		w.Write([]byte(mockResp(map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": "done"}},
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
	client.SetTools(task.Tools(store, acc, nil)...)
	client.SetToolCallCallback(makeToolCallCallback(newSessionSink("sid-e2e-term"), acc))

	if _, err := client.Emit(context.Background(), openai.UserText("go")); err != nil {
		t.Fatal(err)
	}
	// 本回合内的工具结果必须与 tool_calls 配对留在请求里——旧方案在此处插 system 会让 vendor 400。
	mu.Lock()
	firstRoles := strings.Join(secondRoles, ",")
	mu.Unlock()
	if !strings.Contains(firstRoles, "tool") {
		t.Fatalf("本回合第二轮应携带 tool 结果: %v", secondRoles)
	}
	// runChat 的落盘动作：Emit 正常返回后取走挂起段落，追加到历史尾部成为下一轮压缩点。
	pend := acc.TakePendingFinalize()
	if !strings.Contains(pend, "静态系统提示词") || !strings.Contains(pend, "任务已完结") {
		t.Fatalf("挂起段落缺静态提示词或完结说明: %q", pend)
	}
	if again := acc.TakePendingFinalize(); again != "" {
		t.Fatalf("TakePendingFinalize 未清空: %q", again)
	}
	if err := hm.Append(openai.SystemText(pend)); err != nil {
		t.Fatal(err)
	}
	// 第二轮 Emit：procHistory 在最后一条 system 处截断，请求恰好为 [system, user]，
	// 完结 system 即压缩点，且不含任何 tool 角色（旧方案残留的孤儿 tool 会在此 400）。
	if _, err := client.Emit(context.Background(), openai.UserText("next")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := append([]string(nil), nextRoles...)
	sysText := nextSystem
	mu.Unlock()
	if len(got) != 2 || got[0] != "system" || got[1] != "user" {
		t.Fatalf("第二轮消息角色应为 [system, user]: %v", got)
	}
	if !strings.Contains(sysText, "静态系统提示词") || !strings.Contains(sysText, "任务已完结") {
		t.Fatalf("第二轮 system 缺静态提示词或完结说明: %q", sysText)
	}
}

// TestTaskUpdateTerminalFinalizeInterruptE2E 全链路（含插嘴）：同一回合既 Finalize 又注入插嘴，
// 回合末落盘完结 system 并清 ctx 缓存后，下一轮 user 消息仍带 <system-context>。
// 用真实 chatCtx.Build 做 UserMessageAugmenter，才能真实复现"ctx 基线残留导致下一轮不再注入"。
func TestTaskUpdateTerminalFinalizeInterruptE2E(t *testing.T) {
	store, err := task.Open(t.TempDir() + "/tasks.db")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	ts0 := task.Tools(store, nil, &task.SessionCtx{Workdir: "/tmp", WorkdirValidator: func(string) error { return nil }})
	m := execTaskTool(t, ts0, "task_new",
		`{"workdir":"/tmp","title":"e2e-int","description":"插嘴描述"}`)
	var r struct {
		TaskID string `json:"task_id"`
	}
	if err := json.Unmarshal([]byte(m), &r); err != nil || r.TaskID == "" {
		t.Fatalf("task_new 失败: %s", m)
	}
	execTaskTool(t, ts0, "task_plan", `{"task_id":"`+r.TaskID+`","steps":[{"title":"s1","description":"d1"}]}`)
	execTaskTool(t, ts0, "task_next_step", `{"task_id":"`+r.TaskID+`"}`)

	hist := t.TempDir()
	paths := sessionPaths{Home: t.TempDir(), Sandbox: t.TempDir()}

	var mu sync.Mutex
	callCount := 0
	var injectedSeen bool
	var nextUser string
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
				"tool_calls": []map[string]any{{
					"id": "call_1", "type": "function",
					"function": map[string]any{
						"name":      "task_update",
						"arguments": `{"task_id":"` + r.TaskID + `","status":"abandoned","reason":"不再需要"}`,
					},
				}},
			}, "tool_calls")))
			return
		}
		var parsed struct {
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"content"`
			} `json:"messages"`
		}
		json.NewDecoder(req.Body).Decode(&parsed)
		if callCount == 2 {
			for _, msg := range parsed.Messages {
				if msg.Role == "user" && strings.Contains(msg.Text, "插嘴") {
					injectedSeen = true
				}
			}
		} else {
			// 第三个请求：终态后新一轮，末条 user 即本轮用户输入
			for _, msg := range parsed.Messages {
				if msg.Role == "user" {
					nextUser = msg.Text
				}
			}
		}
		w.Write([]byte(mockResp(map[string]any{
			"role":    "assistant",
			"content": []map[string]any{{"type": "text", "text": "done"}},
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
	acc := newToolCallAccum(client, "静态系统提示词", hist)
	client.SetModel("gpt-4")
	client.SetTools(task.Tools(store, acc, nil)...)
	client.SetUserMessageAugmenter(func(msg string) string {
		var cc chatCtx
		ctx, errs := cc.Build(hist, paths)
		for _, e := range errs {
			t.Log(e)
		}
		return ctx + msg
	})
	// 消费点 1：工具结果后注入一条插嘴（用户消息），与工具结果同轮发给 vendor。
	client.SetMessageInjector(func() []openai.Message {
		return []openai.Message{openai.UserText("插嘴")}
	})
	client.SetToolCallCallback(makeToolCallCallback(newSessionSink("sid-e2e-int"), acc))

	if _, err := client.Emit(context.Background(), openai.UserText("go")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	seen := injectedSeen
	mu.Unlock()
	if !seen {
		t.Fatal("本回合第二轮应携带注入的插嘴消息")
	}
	// runChat 回合末：落盘完结 system 成新压缩点，再清一次 ctx 缓存（本任务补修）。
	pend := acc.TakePendingFinalize()
	if !strings.Contains(pend, "任务已完结") {
		t.Fatalf("未挂起完结段落: %q", pend)
	}
	if err := hm.Append(openai.SystemText(pend)); err != nil {
		t.Fatal(err)
	}
	acc.clearCtxCache()

	// 下一轮 user 消息经 UserMessageAugmenter 增广，必须仍带 <system-context>。
	if _, err := client.Emit(context.Background(), openai.UserText("next")); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	got := nextUser
	mu.Unlock()
	if !strings.HasPrefix(got, "<system-context>") {
		t.Fatalf("下一轮 user 消息丢失 <system-context>: %q", got)
	}
	if !strings.Contains(got, paths.Home) {
		t.Fatalf("下一轮 user 消息缺授权路径: %q", got)
	}
}
