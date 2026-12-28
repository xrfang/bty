package serve

import (
	"encoding/json"
	"reflect"
	"testing"

	"go.xrfang.cn/openai"
)

// TestHistoryParamsFromMessage 校验 history 接口的参数快照来源：直接取消息自带的
// openai.Message.Params（用户消息落盘时由 bty 写入，随 history.jsonl 持久化，
// 与 msg-committed 事件同源）。既无 message_params 表，也不再分 selected/sent 两层。
//
// SDK 只给 user 消息打点，故 assistant/tool 消息不带 Params；tool 消息本身也不进
// buildHistory 的可见列表。
func TestHistoryParamsFromMessage(t *testing.T) {
	const sid = "s-history-params"
	// 温度 0.0 必须能透出：paramsWire 用 *float64 承载，不会被 omitempty 吃掉。
	tZero, tHot := 0.0, 1.9

	u0 := openai.UserText("q0")
	u0.ID = "u0"
	u0.Params = &openai.Params{Temperature: &tZero}
	u1 := openai.UserText("q1")
	u1.ID = "u1"
	u1.Params = &openai.Params{Temperature: &tHot, MaxTokens: 4096}
	// 落盘的是用户请求的档位原值（low/medium/high 等），方言映射后的下发值不进快照。
	u2 := openai.UserText("q2")
	u2.ID = "u2"
	u2.Params = &openai.Params{Reasoning: "high", MaxRounds: 40}
	// 老会话/未发参数的消息：没有 Params。
	u3 := openai.UserText("q3")
	u3.ID = "u3"
	a4 := openai.Message{Role: "assistant", ID: "a4", Model: "m1",
		Content: []openai.ContentPart{{Type: "text", Text: "answer"}}}
	tool5 := openai.Message{Role: "tool", ToolCallID: "call-1", ID: "t5",
		Content: []openai.ContentPart{{Type: "text", Text: "ok"}}}

	msgs := []openai.Message{openai.SystemText("sys"), u0, u1, u2, u3, a4, tool5}
	hms, offsets := buildHistory(sid, msgs, 0, 25)
	// 可见：4 条 user + 1 条 assistant；system / tool 被过滤。
	if len(hms) != 5 || len(offsets) != 5 {
		t.Fatalf("可见消息 %d 条（offsets %d），期望 5", len(hms), len(offsets))
	}
	for i, want := range []int{1, 2, 3, 4, 5} {
		if offsets[i] != want || hms[i].Seq != want {
			t.Fatalf("第 %d 条 offset/seq = %d/%d，期望 %d", i, offsets[i], hms[i].Seq, want)
		}
	}

	// 逐条比对：history 输出的 params 就是消息自带 Params 的线上形态，无二次拼装。
	for i, m := range []openai.Message{u0, u1, u2} {
		if got, want := hms[i].Params, toParamsWire(m.Params); !reflect.DeepEqual(got, want) {
			t.Fatalf("第 %d 条 params 不符: got %+v want %+v", i, got, want)
		}
	}
	if p := hms[0].Params; p.Temperature == nil || *p.Temperature != 0 {
		t.Fatalf("温度 0.0 应保留: %+v", p)
	}
	if p := hms[2].Params; p.Reasoning != "high" || p.Temperature != nil {
		t.Fatalf("reasoning 应为档位原值: %+v", p)
	}
	// 无 Params 的 user 消息与 assistant 消息都不带 params（旧表行串味在这里暴露）。
	if hms[3].Params != nil {
		t.Fatalf("无 Params 的消息不应带 params: %+v", hms[3].Params)
	}
	if hms[4].Params != nil {
		t.Fatalf("assistant 消息不应带 params: %+v", hms[4].Params)
	}
	// tool 消息不在可见列表，故只为它的 raw 位置留一个断言：它没有挤进 hms。
	if hms[len(hms)-1].Role != "assistant" {
		t.Fatalf("末条应是 assistant，实际 %q", hms[len(hms)-1].Role)
	}

	// 线上 JSON 形状：params 是单层对象，未设项省略；不再有 selected/sent。
	paramsOf := func(hm historyMsg) map[string]any {
		t.Helper()
		b, err := json.Marshal(hm)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		var wire map[string]any
		if err := json.Unmarshal(b, &wire); err != nil {
			t.Fatalf("unmarshal: %v", err)
		}
		if _, ok := wire["selected"]; ok {
			t.Fatalf("不应再有 selected 字段: %s", b)
		}
		if _, ok := wire["sent"]; ok {
			t.Fatalf("不应再有 sent 字段: %s", b)
		}
		p, _ := wire["params"].(map[string]any)
		return p
	}
	if p := paramsOf(hms[0]); p["temperature"] != float64(0) || len(p) != 1 {
		t.Fatalf("温度 0.0 线上形状不符: %+v", p)
	}
	if p := paramsOf(hms[1]); p["temperature"] != 1.9 || p["max_tokens"] != float64(4096) {
		t.Fatalf("首轮线上取值不符: %+v", p)
	}
	if p := paramsOf(hms[2]); p["reasoning"] != "high" || p["max_rounds"] != float64(40) {
		t.Fatalf("reasoning 档位线上取值不符: %+v", p)
	}
	if p := paramsOf(hms[3]); p != nil {
		t.Fatalf("无 Params 的消息不应出现 params 键: %+v", p)
	}

	// 分页偏移只改 seq 编号，不改参数来源：快照随消息走，不靠 seq 与外部表对齐。
	hmsPaged, _ := buildHistory(sid, msgs, 10, 25)
	if len(hmsPaged) != 5 {
		t.Fatalf("分页后可见消息 %d 条，期望 5", len(hmsPaged))
	}
	if !reflect.DeepEqual(hmsPaged[0].Params, toParamsWire(u0.Params)) || hmsPaged[3].Params != nil {
		t.Fatalf("偏移后 params 不应变化: %+v / %+v", hmsPaged[0].Params, hmsPaged[3].Params)
	}
}

// TestReasoningSnapshotIsGear 与 TestHistoryParamsFromMessage 互补：快照记用户请求的档位原值，
// 方言映射值只用于本轮下发。若快照写映射值，下一轮继承基线会拿映射结果再映射一次。
func TestReasoningSnapshotIsGear(t *testing.T) {
	dialect := map[string]any{"reasoning": map[string]any{"low": "high"}}
	// 下发侧：档位经方言映射后交给 SDK。
	if got := resolveReasoning("low", dialect); got != "high" {
		t.Fatalf("下发值应为映射结果 high，实际 %q", got)
	}

	// 落盘侧：同一档位写进消息 Params 时保持原值，不经过映射。
	u := openai.UserText("q")
	u.ID = "u-gear"
	u.Params = &openai.Params{Reasoning: "low"}
	hms, _ := buildHistory("s-gear", []openai.Message{u}, 0, 25)
	if len(hms) != 1 || hms[0].Params == nil {
		t.Fatalf("应透出 1 条带 params 的消息: %+v", hms)
	}
	if hms[0].Params.Reasoning != "low" {
		t.Fatalf("快照应为档位原值 low，实际 %q", hms[0].Params.Reasoning)
	}
}
