package serve

import (
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestToolCall_IDRoundtrip 验证 chat.ToolCall.ID 字段的 JSON 序列化。
//
// 背景：上游 openai.ToolCallEvent 自 v0.35.0 起在 before/after 事件中
// 暴露 ID 字段（形如 "call_xxx"）。bty 端的 chat.toolCall 必须能在 wire
// 上透传该字段，否则前端无法用 ID 作为 parallel tool call 的聚合键
// （详见 bty_openai_sdk_refactor.md §1.4 / §2.1）。
func TestToolCall_IDRoundtrip(t *testing.T) {
	// 1. 带 ID 的 round-trip
	src := toolCall{
		ID:    "call_abc123",
		Stage: "before",
		Name:  "sqlite_query",
	}
	raw, err := json.Marshal(src)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"id":"call_abc123"`) {
		t.Errorf("expected JSON to contain \"id\":\"call_abc123\", got %s", raw)
	}
	var got toolCall
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if got.ID != "call_abc123" {
		t.Errorf("ID round-trip: got %q, want %q", got.ID, src.ID)
	}
	if got.Stage != "before" || got.Name != "sqlite_query" {
		t.Errorf("other fields lost: %+v", got)
	}

	// 2. omitempty：空 ID 时不输出 id 键（避免老客户端 panic 兼容；上游保证必有值）
	empty := toolCall{Stage: "after", Name: "x"}
	raw2, err := json.Marshal(empty)
	if err != nil {
		t.Fatalf("marshal empty: %v", err)
	}
	if strings.Contains(string(raw2), `"id":`) {
		t.Errorf("empty ID should be omitted, got %s", raw2)
	}
}

// captureWriter 是测试用的 ChatWriter，把 (typ, data) 元组按到达顺序记到缓冲区。
// 缓冲区由 channel 保护，调用者可并发安全地从中读事件。
type captureWriter struct {
	mu   sync.Mutex
	msgs []capturedMsg
}

type capturedMsg struct {
	typ  string
	data []byte
}

func (w *captureWriter) WriteMessage(typ string, data json.RawMessage) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	// 必须 copy，因为 Sink 复用 RawMessage 缓冲。
	cp := make([]byte, len(data))
	copy(cp, data)
	w.msgs = append(w.msgs, capturedMsg{typ: typ, data: cp})
	return nil
}

// snapshot 等待 writer 队列稳定再返回。
//
// sink.fanout → asyncWriter.ch → loop → WriteMessage 是异步多跳，
// 测试里需要等到所有事件落盘后才能断言。
func (w *captureWriter) snapshot(want int) []capturedMsg {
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
	out := make([]capturedMsg, len(w.msgs))
	copy(out, w.msgs)
	return out
}

// TestSink_ParallelWriteTool_NoEventLoss 模拟 SDK 端并发触发 3 个同名 tool 的
// 6 个事件（3 before + 3 after），全部经过 sink.WriteTool → fanout → CaptureWriter。
//
// 验证两件事：
//  1. 所有 6 个事件都到达 writer（无丢失）
//  2. 每个 call_id 在 before 与 after 阶段都出现在 wire 上（含 "id":"call_x"）
//
// 这是 §1.4 并发 bug 的修复证据：旧实现因下游 pendingToolId 单字段，会
// 仅最后一个 tool 的 result 上屏；本测试保证 ID 透传后，前端 Map 聚合能
// 正确匹配。
func TestSink_ParallelWriteTool_NoEventLoss(t *testing.T) {
	sink := newSessionSink("sid-parallel-test")
	w := &captureWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()

	// 三个并发同名 tool，每个 ID 唯一
	cases := []struct {
		id   string
		args string
		res  string
	}{
		{"call_alpha_001", `{"i":1}`, "result-A"},
		{"call_beta_002", `{"i":2}`, "result-B"},
		{"call_gamma_003", `{"i":3}`, "result-C"},
	}

	// 先并发发 3 个 before，再并发发 3 个 after —— 模拟上游 SDK 的
	// "并行工具调用"模式（不保证 before 之间、after 之间的到达顺序）
	var wg sync.WaitGroup
	for _, tc := range cases {
		wg.Go(func() {
			if err := sink.WriteTool(toolCall{
				ID: tc.id, Stage: "before", Name: "sqlite_query", ArgsLen: len(tc.args),
			}); err != nil {
				t.Errorf("WriteTool before %s: %v", tc.id, err)
			}
		})
	}
	wg.Wait()

	for _, tc := range cases {
		wg.Go(func() {
			if err := sink.WriteTool(toolCall{
				ID: tc.id, Stage: "after", Name: "sqlite_query", ResultLen: len(tc.res), Status: "success",
			}); err != nil {
				t.Errorf("WriteTool after %s: %v", tc.id, err)
			}
		})
	}
	wg.Wait()

	msgs := w.snapshot(6)
	if len(msgs) != 6 {
		t.Fatalf("expected 6 tool events, got %d", len(msgs))
	}

	// 检查每个 ID 在 before 与 after 阶段都出现过
	type count struct{ before, after int }
	seen := map[string]*count{}
	for _, m := range msgs {
		if m.typ != "tool" {
			t.Fatalf("unexpected msg type %q", m.typ)
		}
		var tc toolCall
		if err := json.Unmarshal(m.data, &tc); err != nil {
			t.Fatalf("unmarshal %s: %v", m.data, err)
		}
		if tc.ID == "" {
			t.Errorf("event missing id: %s", m.data)
		}
		if _, ok := seen[tc.ID]; !ok {
			seen[tc.ID] = &count{}
		}
		switch tc.Stage {
		case "before":
			seen[tc.ID].before++
		case "after":
			seen[tc.ID].after++
		}
	}
	for _, tc := range cases {
		c := seen[tc.id]
		if c == nil {
			t.Errorf("id %s missing entirely from sink output", tc.id)
			continue
		}
		if c.before != 1 || c.after != 1 {
			t.Errorf("id %s: before=%d after=%d (want 1/1)", tc.id, c.before, c.after)
		}
	}
}
