package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// captureWriter 是与 chat/protocol_test.go 同款的 ChatWriter 实现：
// 把 (typ, data) 元组按到达顺序记到缓冲区，调用方可并发安全地读取。
//
// 重复定义是因为 chat 包测试无法跨包导出。行为一致即可。
type cbCaptureWriter struct {
	mu   sync.Mutex
	msgs []capturedCallbackMsg
}

type capturedCallbackMsg struct {
	typ  string
	data []byte
}

func (w *cbCaptureWriter) WriteMessage(typ string, data json.RawMessage) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	cp := make([]byte, len(data))
	copy(cp, data)
	w.msgs = append(w.msgs, capturedCallbackMsg{typ: typ, data: cp})
	return nil
}

// snapshot 等待 writer 队列稳定再返回（fanout 是异步多跳）。
func (w *cbCaptureWriter) snapshot(want int) []capturedCallbackMsg {
	deadline := time.Now().Add(2 * time.Second)
	var last int
	for time.Now().Before(deadline) {
		w.mu.Lock()
		n := len(w.msgs)
		w.mu.Unlock()
		if n == last && n >= want {
			break
		}
		last = n
		time.Sleep(5 * time.Millisecond)
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	out := make([]capturedCallbackMsg, len(w.msgs))
	copy(out, w.msgs)
	return out
}

// TestMakeToolCallCallback_ParallelToolCalls 端到端验证 v0.35 SDK 升级后
// 并发 tool call 链路在 bty 端不丢事件、不丢 ID。
//
// 链路：mock openai server → openai.Client.Emit → 3 并发 tool goroutine →
//
//	openai.ToolCallEvent.ID → makeToolCallCallback(sink) →
//	sink.WriteTool(toolCall{ID: evt.ID,...}) → asyncWriter → captureWriter。
//
// 这是 §1.4 并发 bug 的端到端修复证据：
//   - 旧链路：callback 单字段读 evt.ID 之前的版本，前端 pendingToolId 单字段被覆盖
//   - 新链路：evt.ID 一路透传到 wire 上的 "id":"call_xxx"，前端用 Map<id, index> 聚合
//
// 不依赖真实 LLM，全走 httptest。
func TestMakeToolCallCallback_ParallelToolCalls(t *testing.T) {
	// 3 个 tool 每个 ID 唯一，模拟 OpenAI 并行 tool_call
	wantIDs := []string{"call_alpha_001", "call_beta_002", "call_gamma_003"}
	wantResults := []string{"A-ok", "B-ok", "G-ok"}

	callCount := 0
	// 用 JSON 字符串直接构造 OpenAI 响应，绕开 go.xrfang.cn/openai/internal
	// （internal 包不允许跨包导入；SDK 端自己 client_test.go 能用是因为它本身
	// 在 openai 包内。bty 是 openai 的下游用户，只能用 wire 上的 JSON 表达。）。
	parallelResp := `{
		"id": "chatcmpl-test-1",
		"created": 1700000000,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {
				"role": "assistant",
				"tool_calls": [
					{"id": "` + wantIDs[0] + `", "type": "function", "function": {"name": "alpha_tool", "arguments": "{\"i\":1}"}},
					{"id": "` + wantIDs[1] + `", "type": "function", "function": {"name": "beta_tool", "arguments": "{\"i\":2}"}},
					{"id": "` + wantIDs[2] + `", "type": "function", "function": {"name": "gamma_tool", "arguments": "{\"i\":3}"}}
				]
			},
			"finish_reason": "tool_calls"
		}]
	}`
	finalResp := `{
		"id": "chatcmpl-test-2",
		"created": 1700000001,
		"model": "gpt-4",
		"choices": [{
			"index": 0,
			"message": {"role": "assistant", "content": "all done"},
			"finish_reason": "stop"
		}]
	}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callCount++
		// 必须 drain request body 以让 client 能复用连接
		_ = json.NewDecoder(r.Body).Decode(new(any))
		switch callCount {
		case 1:
			_, _ = w.Write([]byte(parallelResp))
		default:
			_, _ = w.Write([]byte(finalResp))
		}
	}))
	defer server.Close()

	// 三个真实可执行 tool（与生产链路一致）
	alpha := tool.New("alpha_tool", "A").Func(func() ([]openai.ContentPart, error) { return openai.TextContent(wantResults[0]), nil })
	beta := tool.New("beta_tool", "B").Func(func() ([]openai.ContentPart, error) { return openai.TextContent(wantResults[1]), nil })
	gamma := tool.New("gamma_tool", "G").Func(func() ([]openai.ContentPart, error) { return openai.TextContent(wantResults[2]), nil })

	client, err := openai.New("test-key", server.URL)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	client.SetModel("gpt-4")
	client.SetTools(alpha, beta, gamma)

	// bty 端生产 sink（用 captureWriter 作为最终订阅者）
	sink := newSessionSink("sid-e2e-parallel")
	w := &cbCaptureWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()

	// ★关键：注册与 aux_chat.go 完全等价的 callback 闭包
	client.SetToolCallCallback(makeToolCallCallback(sink, nil))

	// 触发完整一轮 emit
	_, err = client.Emit(context.Background(), openai.UserText("do all three in parallel"))
	if err != nil {
		t.Fatalf("Emit: %v", err)
	}

	// 等到 6 个事件（3 before + 3 after）全部就位
	msgs := w.snapshot(6)
	// 过滤只保留 tool 事件（理论上 sink 上的 tool 调用全部是 type="tool"，但保险起见过滤一下）
	toolMsgs := msgs[:0]
	for _, m := range msgs {
		if m.typ == "tool" {
			toolMsgs = append(toolMsgs, m)
		}
	}
	if len(toolMsgs) != 6 {
		t.Fatalf("expected 6 tool events, got %d", len(toolMsgs))
	}

	// 校验每个 ID 在 before+after 各 1 次，且 result 字段透传正确
	type cnt struct{ before, after int }
	seen := make(map[string]*cnt)
	resultLens := make(map[string]int)
	statusByID := make(map[string]string)
	for _, m := range toolMsgs {
		var tc toolCall
		if err := json.Unmarshal(m.data, &tc); err != nil {
			t.Fatalf("unmarshal %s: %v", m.data, err)
		}
		if tc.ID == "" {
			t.Errorf("event missing id: %s", m.data)
			continue
		}
		if _, ok := seen[tc.ID]; !ok {
			seen[tc.ID] = &cnt{}
		}
		switch tc.Stage {
		case "before":
			seen[tc.ID].before++
		case "after":
			seen[tc.ID].after++
			resultLens[tc.ID] = tc.ResultLen
			statusByID[tc.ID] = tc.Status
		}
	}

	for i, id := range wantIDs {
		c := seen[id]
		if c == nil {
			t.Errorf("id %s missing entirely from sink output", id)
			continue
		}
		if c.before != 1 {
			t.Errorf("id %s: before=%d, want 1", id, c.before)
		}
		if c.after != 1 {
			t.Errorf("id %s: after=%d, want 1", id, c.after)
		}
		if statusByID[id] != "success" {
			t.Errorf("id %s: status=%q, want %q", id, statusByID[id], "success")
		}
		wantLen := len(wantResults[i])
		if resultLens[id] != wantLen {
			t.Errorf("id %s: result_len=%d, want %d", id, resultLens[id], wantLen)
		}
	}

	// 关键不变量：6 条 toolCall 在 wire JSON 上必须出现 "id":"call_xxx"
	// （验证 evt.ID 真的被 bty 写到了 toolCall.ID 而不是被丢弃）
	idHits := make(map[string]int)
	for _, m := range toolMsgs {
		var raw map[string]any
		_ = json.Unmarshal(m.data, &raw)
		if id, ok := raw["id"].(string); ok {
			idHits[id]++
		}
	}
	for _, id := range wantIDs {
		if idHits[id] != 2 {
			t.Errorf("id %s appears %d times in wire output (want 2: before + after)", id, idHits[id])
		}
	}
}
