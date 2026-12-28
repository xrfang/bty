package serve

import (
	"go.xrfang.cn/openai"
)

// makeToolCallCallback 返回 bty 端实际使用的 ToolCallCallback 闭包：
// 把 openai.ToolCallEvent 字段透传成 toolCall（wire 协议），写进 sink
// 给前端订阅。
//
// Arguments / Results 不透传（避免 fs_write.content / sandbox 大输出进前端 JS heap），
// before 时算好 Summary、after 时算好 Status。Arguments / Results 仍以
// ArgsLen / ResultLen 上报，便于日志与未来 header 提示。
//
// 字段对齐详见 bty_openai_sdk_refactor.md §2.1.1。并发安全：
//   - evt 是值传递，每个 tool goroutine 拿独立副本
//   - sink.WriteTool 内部有 RWMutex + 独立 writer goroutine，
//     可被多个 callback goroutine 并发调用而不丢事件
//
// 抽取出来便于：1) aux_chat.go 与 test 共用同一份闭包实现，避免
// "测试通过但生产错" 的典型 bug；2) 单测能直接验证 SDK 端 callback
// 流程的 ID 透传，而不仅仅测 sink 层。
func makeToolCallCallback(sink *sessionSink, acc *toolCallAccum) openai.ToolCallCallback {
	return func(evt openai.ToolCallEvent) {
		if acc != nil {
			acc.observe(evt) // 沉淀累积与锚点切换（串行分发：先累积再推前端）
		}
		tc := toolCall{
			ID:    evt.ID, // parallel tool 并发场景下作为前端聚合键（见 bty_openai_sdk_refactor.md §1.4）
			Stage: evt.Stage,
			Name:  evt.Name,
		}
		if evt.Stage == "before" {
			tc.Summary = toolSummary(evt.Name, evt.Arguments)
			tc.ArgsLen = len(evt.Arguments)
		} else {
			tc.Status, tc.Error, tc.ResultLen = toolStatus(evt.Name, evt.Results)
		}
		sink.WriteTool(tc)
	}
}
