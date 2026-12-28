package serve

import (
	"encoding/json"
	"testing"

	"go.xrfang.cn/openai"
)

// unmarshalMessage 经 JSON 反序列化构造消息（ToolCall 类型未导出，无法字面量构造）。
func unmarshalMessage(s string) (openai.Message, error) {
	var m openai.Message
	err := json.Unmarshal([]byte(s), &m)
	return m, err
}

// textOf 提取消息首个 text part，便于断言。
func textOf(m openai.Message) string {
	for _, p := range m.Content {
		if p.Text != "" {
			return p.Text
		}
	}
	return ""
}

// rolesOf 返回消息序列的 role 快照。
func rolesOf(msgs []openai.Message) []string {
	out := make([]string, len(msgs))
	for i, m := range msgs {
		out[i] = m.Role
	}
	return out
}

func rolesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestInsertBeforeLastToolCalls(t *testing.T) {
	sys := openai.SystemText("FINISH")
	toolCallMsg, err := unmarshalMessage(`{"role":"assistant","tool_calls":[{"id":"t1","type":"function","function":{"name":"fs_read","arguments":"{}"}}]}`)
	if err != nil {
		t.Fatal(err)
	}
	toolMsg := openai.Message{Role: "tool", ToolCallID: "t1"}
	final := openai.Message{Role: "assistant"}

	msgs := []openai.Message{
		openai.SystemText("base"),
		{Role: "user"},
		toolCallMsg,
		toolMsg,
		final,
	}
	got := insertBeforeLastToolCalls(msgs, sys)
	wantRoles := []string{"system", "user", "system", "assistant", "tool", "assistant"}
	if !rolesEqual(rolesOf(got), wantRoles) {
		t.Fatalf("role 顺序不符: got %v want %v", rolesOf(got), wantRoles)
	}
	if textOf(got[2]) != "FINISH" {
		t.Fatalf("system 应插在最后一条 tool_calls 之前，got %q", textOf(got[2]))
	}
	// 其余消息内容与顺序不变
	if got[3].ToolCallID != "t1" || got[4].ToolCallID != "t1" {
		if got[4].ToolCallID != "t1" {
			t.Fatalf("tool 消息顺序被破坏")
		}
	}
	if got[5].Role != "assistant" || len(got[5].ToolCalls) != 0 {
		t.Fatalf("尾部 assistant 消息应保留在末尾")
	}
}

func TestInsertBeforeLastToolCallsNoToolCalls(t *testing.T) {
	sys := openai.SystemText("FINISH")
	msgs := []openai.Message{
		openai.SystemText("base"),
		{Role: "user"},
		{Role: "assistant"},
	}
	got := insertBeforeLastToolCalls(msgs, sys)
	wantRoles := []string{"system", "user", "assistant", "system"}
	if !rolesEqual(rolesOf(got), wantRoles) {
		t.Fatalf("无 tool_calls 时应尾部追加: got %v", rolesOf(got))
	}
	if textOf(got[3]) != "FINISH" {
		t.Fatalf("追加的应是完结 system")
	}
}

func TestInsertBeforeLastToolCallsEmpty(t *testing.T) {
	sys := openai.SystemText("FINISH")
	got := insertBeforeLastToolCalls(nil, sys)
	if len(got) != 1 || got[0].Role != "system" {
		t.Fatalf("空历史应直接追加 system，got %v", rolesOf(got))
	}
}

// T-1: Redirect 失败（client 未装配）不置 needRebuild，避免「切换没发生却重建」。
func TestRedirectFailureDoesNotSetRebuild(t *testing.T) {
	acc := newToolCallAccum(nil, "SYS", t.TempDir())
	if err := acc.Redirect("TASK", "AGENT"); err == nil {
		t.Fatal("client 未装配时 Redirect 应报错")
	}
	if acc.consumeRebuild() {
		t.Fatal("Redirect 失败后不应置 needRebuild")
	}
}

// T-2: consumeRebuild 一次性——首次取走置位值并清位，第二次为 false。
func TestConsumeRebuildOneShot(t *testing.T) {
	acc := newToolCallAccum(nil, "SYS", t.TempDir())
	acc.needRebuild = true
	if !acc.consumeRebuild() {
		t.Fatal("首次 consumeRebuild 应为 true")
	}
	if acc.consumeRebuild() {
		t.Fatal("第二次 consumeRebuild 应为 false（标志已清）")
	}
}
