package serve

import "encoding/json"

// wsMessage WebSocket 统一信封。
//
// 所有消息都带 SessionID，前端按 session_id 路由到对应 SessionView。
// Type 取值：watch / send / retry-now / cancel / sync / session / chunk / tool / error。
type wsMessage struct {
	Type      string          `json:"type"`
	SessionID string          `json:"session_id,omitempty"`
	Data      json.RawMessage `json:"data,omitempty"`
}

// drawerItem 用户消息中引用的上传文件（"文件抽屉"条目）。
//
// 现行用法只支持图片。未来扩展到 pdf / zip / 源码等非图片时，
// 可按 Mime 字段分发：image/* -> image_url dataURL，application/pdf -> OpenAI
// Files API 等。Mime 可选 —— 当前 buildUserMessage 仍按文件扩展名自行判定 mime
// 并校验白名单；保留 Mime 字段是为了未来上传接口回包带上 mime 时，前端无需再猜。
type drawerItem struct {
	RelPath string `json:"relpath"`        // 上传时返回的 relpath
	Mime    string `json:"mime,omitempty"` // 文件 mime（可选）
}

// sendInput 前端→后端：触发（或继续）某 session 的 LLM 调用。
// SessionID 由对应的 watch 消息决定，不在这里带。
type sendInput struct {
	// Vendor/Model 为空时，使用当前 default profile 的第一个可用模型；
	// 否则使用用户指定的供应商/模型（需校验 active 状态）。
	Content string       `json:"content"`
	Vendor  string       `json:"vendor,omitempty"`
	Model   string       `json:"model,omitempty"`
	Refs    []drawerItem `json:"refs,omitempty"`
	// ID 仅插嘴（LLM 输出中发送）时由前端携带，用于取消排队中的插嘴；正常发送为空。
	ID string `json:"id,omitempty"`
	// Params 是本轮生成参数的补丁（可选）：缺省字段 = 未携带（沿用会话覆盖 / 全局默认），
	// reasoning 指向空串 = 清除会话覆盖。解析入口在 handleWebSocket 的 "send" 分支，
	// 解析后的 selected 才进 runChat——服务端是参数的唯一解释者。
	Params *paramsPatch `json:"params,omitempty"`
}

type sessionInfo struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	// Home 是惰性派生的 project home 路径；前端据此同步渲染侧栏 proj 与抽屉。
	Home string `json:"home,omitempty"`
}

// chunk 后端->前端：LLM 流式片段。
//
// Reasoning / Content 是片段增量；Finish 非空表示一条消息结束（即将落盘），
// 是切分消息气泡的边界。Time 仅在 Finish != "" 时携带，用于覆盖气泡底部时间戳。
// Seq 是 SessionSink 维护的单调递增序号（跨 emit 不重置），用于前端续传去重。
type chunk struct {
	Seq       uint64 `json:"seq,omitempty"`
	Reasoning string `json:"reasoning,omitempty"`
	Content   string `json:"content,omitempty"`
	Model     string `json:"model,omitempty"`
	Vendor    string `json:"vendor,omitempty"`
	Finish    string `json:"finish,omitempty"`
	Time      int64  `json:"time,omitempty"`
}

// watchInput 前端->后端：watch 消息的可选参数。
type watchInput struct {
	FromSeq uint64 `json:"from_seq,omitempty"`
}

// activeHistoryMsg 正在流式生成中的半条消息（从 chunk buffer 累积）。
// 由 SessionSink.ActiveMsg 返回，HTTP history API 透传给前端作为 active 消息。
type activeHistoryMsg struct {
	Reasoning string
	Content   string
	Model     string
	Vendor    string
	Time      int64  // 最近活跃时间（HTTP 请求时刻），用于气泡底部时间戳
	Seq       uint64 // 当前最后一片 chunk 的 seq
}

// syncState 后端→前端：replay 完成后通知前端进入 live 模式。
type syncState struct {
	State string `json:"state"` // "live"
}

// chatError 后端→前端：错误消息。
//
// Type 错误类型分类：
//   - "cancel":    用户取消 (context canceled)
//   - "auth":      认证/授权失败 (401, 403)
//   - "rate_limit": 请求限流 (429)
//   - "server":    服务端错误 (5xx)
//   - "max_calls": 工具调用轮数超过 N（N 为 profile 配置的 max_rounds，默认 25）
//   - "truncated": 输出截断重试次数用尽（length 反复不收敛）
//   - "unknown":   其他未知错误（含配置问题，半途发生概率极低）
//
// Title 友好的简短描述，显示在错误卡片的标题位置。
// Message 用户可读错误信息（优先取 JSON error.message，否则退化为 "HTTP <code>"）。
// RequestID 上游聚合层错误的 request_id（native 格式没有），用于工单定位。
// Detail 完整原始错误（含 stack trace），ErrorCard 展开时展示。
type chatError struct {
	Type    string `json:"type,omitempty"`       // 错误类型分类
	Title   string `json:"title,omitempty"`      // 友好的简短描述
	Message string `json:"message"`              // 用户可读错误信息
	ReqID   string `json:"request_id,omitempty"` // 上游 request_id（仅聚合层错误有）
	Detail  string `json:"detail,omitempty"`     // 完整原始错误（含 stack trace）
	Fatal   bool   `json:"fatal,omitempty"`      // 是否致命错误
	// retry 类型专用：等待中的自动重试状态。
	Attempt int `json:"attempt,omitempty"`
	Delay   int `json:"delay_seconds,omitempty"`
}

// toolCall 工具调用事件（与 openai.toolCallEvent 对应）。Stage="before" 表示工具开始执行，
// "after" 表示执行完成（含 Error）。
//
// ID 取自上游 OpenAI 协议字段，格式形如 "call_xxx"。同名 tool 并发时
// 作为聚合键，避免单字段覆盖导致 result/error 丢失（见 bty_openai_sdk_refactor.md §1.4）。
//
// Arguments / Result 不在 wire 上携带（前端展开折叠时按需通过 GET /api/sessions/{id}/tool-detail/{tool_id} 拉取），
// 避免 fs_write.content / sandbox 大输出等塞满前端 JS heap。Header 用 Summary（before 时算好）+ Status（after 时算好）渲染。
type toolCall struct {
	ID        string `json:"id,omitempty"` // OpenAI tool_call id；parallel tool 并发场景的聚合键
	Stage     string `json:"stage"`        // "before" | "after"
	Name      string `json:"name"`
	Summary   string `json:"summary,omitempty"`    // header 内嵌摘要（before 时已可算）
	Status    string `json:"status,omitempty"`     // after 时填："success" | "warn" | "failed"
	Error     string `json:"error,omitempty"`      // after 时填，体积小不懒加载
	ArgsLen   int    `json:"args_len,omitempty"`   // before 时填，便于 header 提示用
	ResultLen int    `json:"result_len,omitempty"` // after 时填
}
