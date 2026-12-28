package serve

import (
	"encoding/json"
	"sync"
	"time"

	"go.xrfang.cn/openai"
)

// chatWriter 接收任意 chat WS 消息的写入目标。
//
// 消息以 (typ, data) 元组传入：typ 是 WSMessage.Type，data 是已序列化的 JSON。
// 实现：wsWriter（推 WS）。
type chatWriter interface {
	WriteMessage(typ string, data json.RawMessage) error
}

// metaEvent session 级元事件（与 chunk 流完全独立）。
//
// 用于在 sink 没人订阅 chunk 时也能送达的会话生命周期事件，例如：
//   - title-changed：标题更新（用户首条消息触发）
//   - session-active：runChat 启动（让 sidebar 红边条 / send 停止按钮恢复）
//   - chat-finished：runChat 退出（用于清理 streaming 标志 + unread 标记）
//   - session-deleted：空 session 被后端 GC 删除（另一 tab 新建触发），各 tab 即时移除
//   - msg-committed：user 消息落盘（携带 raw seq + client_id，前端回填气泡导航坐标）
//   - title-failed：自动标题生成失败（前端 toast 提示）
//
// 通过 onMetaEmit 回调路由到 session owner 的所有 wsconn，不依赖 writers 列表。
type metaEvent struct {
	Type  string `json:"type"` // "title-changed" | "title-failed" | "session-active" | "chat-finished" | "interrupt-consumed" | "session-deleted" | "msg-committed" | "workdir-switched" | "ctx-pct"
	Title string `json:"title,omitempty"`
	// workdir-switched 专用：隐式 workdir 自动对齐后的新 project home 路径
	Proj string `json:"proj,omitempty"`
	// title-failed 专用：失败原因摘要
	Message string `json:"message,omitempty"`
	Unread  int    `json:"unread,omitempty"`
	Reason  string `json:"reason,omitempty"`
	// msg-committed 专用：user 消息落盘通知。seq 为 jsonl raw 序号（区别于 chunk 流序号）。
	Role     string `json:"role,omitempty"`
	Seq      *int   `json:"seq,omitempty"`
	ClientID string `json:"client_id,omitempty"`
	Content  string `json:"content,omitempty"`
	Time     int64  `json:"time,omitempty"`
	// msg-committed 专用：本轮实际发送给模型的参数，取自落盘消息自带的 Params。
	// 消息无快照时省略整个字段。
	Params *paramsWire `json:"params,omitempty"`
	// ctx-pct 专用：该会话最新上下文占用百分比（0..100），指针以区分 0 与缺省
	CtxPct *int `json:"ctx_pct,omitempty"`
}

// paramsWire 是 msg-committed 与 history 接口共用的参数快照线上形态。
// 与落盘结构保持同一组字段名，前端因此只需认识一种形状。
type paramsWire struct {
	Temperature *float64 `json:"temperature,omitempty"`
	Reasoning   string   `json:"reasoning,omitempty"`
	MaxTokens   int      `json:"max_tokens,omitempty"`
	MaxRounds   int      `json:"max_rounds,omitempty"`
}

// toParamsWire 把消息自带的参数快照转成线上形态；无快照返回 nil（JSON 里省略该字段）。
func toParamsWire(p *openai.Params) *paramsWire {
	if p == nil {
		return nil
	}
	return &paramsWire{
		Temperature: p.Temperature,
		Reasoning:   p.Reasoning,
		MaxTokens:   p.MaxTokens,
		MaxRounds:   p.MaxRounds,
	}
}

// chunkBuffer 按消息切分的 chunk 序列。
//
// 每个元素是一条"未落盘消息"的所有 chunk（含最后那片带 Finish 的）。
// 消息落盘成功后调 DropLast 移除最后一条。
type chunkBuffer struct {
	mu       sync.Mutex
	messages [][]chunk
}

// Append 把 chunk 加入缓冲。

// 规则：续写到"最后一条消息的最后一片 Finish == 空"的后面；否则开新消息。
func (b *chunkBuffer) Append(c chunk) {
	b.mu.Lock()
	defer b.mu.Unlock()
	last := len(b.messages) - 1
	if last >= 0 && b.messages[last][len(b.messages[last])-1].Finish == "" {
		b.messages[last] = append(b.messages[last], c)
		return
	}
	b.messages = append(b.messages, []chunk{c})
}

// Replay 返回所有未落盘消息的 chunk 副本。
func (b *chunkBuffer) Replay() [][]chunk {
	b.mu.Lock()
	defer b.mu.Unlock()
	out := make([][]chunk, len(b.messages))
	for i, msg := range b.messages {
		out[i] = append([]chunk(nil), msg...)
	}
	return out
}

// ReplaySince 返回 seq > fromSeq 的 chunk 副本（按消息分组）。
// fromSeq=0 返回所有 seq>=1 的 chunk（与 Replay 等价，兼容旧前端）。
func (b *chunkBuffer) ReplaySince(fromSeq uint64) [][]chunk {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out [][]chunk
	for _, msg := range b.messages {
		var filtered []chunk
		for _, c := range msg {
			if c.Seq > fromSeq {
				filtered = append(filtered, c)
			}
		}
		if len(filtered) > 0 {
			out = append(out, filtered)
		}
	}
	return out
}

// ActiveMsg 返回最后一条 in-progress 消息的累积内容。
// ok=true 仅当最后一片 Finish==""（消息仍在流式中）。
//
// Time 用 HTTP 请求时刻填充：chunk 仅在 Finish!="" 时携带 Time，
// 而 in-progress 时最后一片 Finish==""，没有 chunk 自带 Time。
// 前端会在 chat-finished 后通过 tail:1 reload 拿 jsonl 的真正落盘时间覆盖。
func (b *chunkBuffer) ActiveMsg() (am activeHistoryMsg, ok bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.messages) == 0 {
		return am, false
	}
	last := b.messages[len(b.messages)-1]
	if len(last) == 0 {
		return am, false
	}
	if last[len(last)-1].Finish != "" {
		return am, false
	}
	for _, c := range last {
		am.Reasoning += c.Reasoning
		am.Content += c.Content
		if c.Model != "" {
			am.Model = c.Model
		}
		if c.Vendor != "" {
			am.Vendor = c.Vendor
		}
	}
	am.Time = time.Now().Unix()
	am.Seq = last[len(last)-1].Seq
	return am, true
}

// DropLast 移除最后一条消息的 chunk（emit 落盘成功后调）。
func (b *chunkBuffer) DropLast() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(b.messages) > 0 {
		b.messages = b.messages[:len(b.messages)-1]
	}
}

// Clear 清空缓冲。
//
// 一次完整的 client.Emit 返回后，所有 chunk 都已经落盘，buffer 中不再
// 需要保留任何消息；Clear 防止 tool_calls 等中间消息残留，避免重连后
// replay 误把已结束的 session 重新点亮为 streaming 状态。
func (b *chunkBuffer) Clear() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.messages = nil
}

// writerQueueSize 单个 writer 异步队列深度。
//
// 经验值 64：覆盖典型 chunk 速率（每秒几十到几百）下的网络抖动；满则丢
// 弃 + 日志，由前端重连后的 replay 兜底。
//
// 调小 = 更激进丢弃（保护 sink 吞吐）；调大 = 更多缓冲（保护瞬时突发，
// 但每个订阅者占约 64 * sizeof(writerMsg) 内存）。
const writerQueueSize = 64

// writerMsg 是 asyncWriter 内部队列的载荷。
type writerMsg struct {
	typ  string
	data json.RawMessage
}

// asyncWriter 把同步阻塞的 chatWriter 包成异步。
//
// 每个 asyncWriter 独立 goroutine 串行调用 inner.WriteMessage；fanout
// 通过非阻塞 trySend 投递，队列满则丢弃 + 日志。
//
// 关键不变量：解决"任一 ws 慢 → 同步串行写 → 所有 session chunk 卡住 →
// buffer 无限增长 → OOM。一个 writer 卡死只阻塞它自己的
// goroutine，不影响 fanout 和其他 writer。
//
// 生命周期：Subscribe 调 newAsyncWriter → unsub 在从 s.writers 移除后调
// stop() → close(ch) → goroutine 排空剩余消息后退出。
type asyncWriter struct {
	sid       string
	inner     chatWriter
	ch        chan writerMsg
	closeOnce sync.Once
	done      chan struct{}
}

func newAsyncWriter(sid string, inner chatWriter) *asyncWriter {
	a := &asyncWriter{
		sid:   sid,
		inner: inner,
		ch:    make(chan writerMsg, writerQueueSize),
		done:  make(chan struct{}),
	}
	go a.loop()
	return a
}

func (a *asyncWriter) loop() {
	defer close(a.done)
	for m := range a.ch {
		// WriteMessage 的 error 保持原 fanout 行为：忽略。WS 真断了由
		// unsub / conn close 路径兜底，这里不重复处理。
		_ = a.inner.WriteMessage(m.typ, m.data)
	}
}

// trySend 非阻塞投递。队列满丢弃并通过 onSinkEvent 记一条 sink drop。
func (a *asyncWriter) trySend(typ string, data json.RawMessage) {
	select {
	case a.ch <- writerMsg{typ: typ, data: data}:
	default:
		onSinkEvent("sink drop", "sid", a.sid, "reason", "queue full", "type", typ)
	}
}

// drain 排空 channel 中已入队的消息，按 FIFO 顺序同步写回底层 writer。
// 用于 error/meta 发送前：确保这些关键控制消息到达时，之前生成的 chunk
// 已经先到达前端，避免前端先看到错误卡又继续收到旧 chunk。
func (a *asyncWriter) drain() {
	for {
		select {
		case m := <-a.ch:
			_ = a.inner.WriteMessage(m.typ, m.data)
		default:
			return
		}
	}
}

// stop 关闭 channel 并等待 goroutine 排空后退出。
//
// 调用方必须确保 asyncWriter 已从 s.writers 移除，否则可能在 close 后
// 还有 trySend 写入已关闭 channel 引发 panic。调用约定见 Subscribe 的
// unsub 闭包。
func (a *asyncWriter) stop() {
	a.closeOnce.Do(func() {
		close(a.ch)
	})
	<-a.done
}

// sessionSink 单个 session 的消息分发器。
//
// chunk 流：Writechunk / WriteTool / WriteError -> writers 列表（需 Subscribe 才投递）。
// meta 事件：EmitMeta -> onMetaEmit 回调 -> main 包路由到该用户的所有 wsconn。
//
// writers 列表里的元素是 *asyncWriter：fanout 只做非阻塞 enqueue，真正
// 的 conn.Write 在各自的 goroutine 里串行执行。
type sessionSink struct {
	sid     string
	mu      sync.RWMutex
	writers []*asyncWriter
	buffer  *chunkBuffer
	seq     uint64 // 单调递增 chunk 序号，跨 emit 不重置
}

func newSessionSink(sid string) *sessionSink {
	return &sessionSink{sid: sid, buffer: &chunkBuffer{}}
}

// Writechunk 分发一个 chunk：分配 seq、写 buffer、推所有 writers。
func (s *sessionSink) WriteChunk(c chunk) error {
	s.seq++
	c.Seq = s.seq
	s.buffer.Append(c)
	raw, err := json.Marshal(c)
	if err != nil {
		return err
	}
	s.fanout("chunk", raw)
	return nil
}

// WriteTool 分发 tool 调用事件（不缓存，记日志便于排障）。
func (s *sessionSink) WriteTool(t toolCall) error {
	raw, err := json.Marshal(t)
	if err != nil {
		return err
	}
	s.fanout("tool", raw)
	if t.Stage == "before" {
		onSinkEvent("tool start", "sid", s.sid, "name", t.Name, "args_len", t.ArgsLen)
	} else {
		onSinkEvent("tool done", "sid", s.sid, "name", t.Name,
			"result_len", t.ResultLen, "err", t.Error)
	}
	return nil
}

// WriteError 分发错误事件（不缓存）。
// 同时通过 onSinkEvent 记一条 chat error 日志。
// 注意：关键控制消息直接同步写，发送前先 drain 异步队列里的 chunk，
// 避免 error 被 chunk 挤掉或顺序错乱。
func (s *sessionSink) WriteError(message string) error {
	raw, err := json.Marshal(chatError{Message: message})
	if err != nil {
		return err
	}
	s.writeReliable("error", raw)
	onSinkEvent("chat error", "sid", s.sid, "message", message)
	return nil
}

// writeChatError 分发带分类的错误事件。
// Type/Title 用于前端友好显示，Message 放入折叠详情。
func (s *sessionSink) writeChatError(e chatError) error {
	raw, merr := json.Marshal(e)
	if merr != nil {
		return merr
	}
	s.writeReliable("error", raw)
	onSinkEvent("chat error", "sid", s.sid, "type", e.Type, "title", e.Title, "message", e.Message)
	return nil
}

// EmitMeta 通过 onMetaEmit 回调路由 meta 事件。
// main 包的回调查 session owner uid，推送给该用户的所有 wsconn。
// 发送前先 drain 异步 chunk 队列，保证 meta 在已有 chunk 之后发出。
func (s *sessionSink) EmitMeta(m metaEvent) {
	s.drainWriters()
	onMetaEmit(s.sid, m)
}

// writeReliable 把消息同步投递给所有 writer，发送前先排空各自的 chunk 队列。
// 用于 error/meta 等必须送达的关键控制消息。
func (s *sessionSink) writeReliable(typ string, data json.RawMessage) {
	s.mu.RLock()
	writers := make([]*asyncWriter, len(s.writers))
	copy(writers, s.writers)
	s.mu.RUnlock()
	for _, a := range writers {
		a.drain()
		_ = a.inner.WriteMessage(typ, data)
	}
}

// drainWriters 排空所有 writer 的 chunk 队列。
func (s *sessionSink) drainWriters() {
	s.mu.RLock()
	writers := make([]*asyncWriter, len(s.writers))
	copy(writers, s.writers)
	s.mu.RUnlock()
	for _, a := range writers {
		a.drain()
	}
}

// fanout 把消息非阻塞投递给所有 writer。
//
// 关键变更：不再持锁做同步 WriteMessage。每个 writer 内部独立
// goroutine，fanout 只负责 trySend；队列满丢弃，由前端 reconnect+replay 兜底。
func (s *sessionSink) fanout(typ string, data json.RawMessage) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, a := range s.writers {
		a.trySend(typ, data)
	}
}

// Subscribe 注册一个 writer，返回 unsub 函数。
//
// 内部把传入的 chatWriter 包成 asyncWriter：独立 goroutine + 有界队列。
// unsub 必须被调用以释放 goroutine，否则每次切 session 都泄漏一个。
func (s *sessionSink) Subscribe(w chatWriter) func() {
	a := newAsyncWriter(s.sid, w)
	s.mu.Lock()
	s.writers = append(s.writers, a)
	s.mu.Unlock()
	return func() {
		s.mu.Lock()
		var found *asyncWriter
		for i, x := range s.writers {
			if x == a {
				s.writers = append(s.writers[:i], s.writers[i+1:]...)
				found = a
				break
			}
		}
		s.mu.Unlock()
		if found != nil {
			// 在锁外 stop：stop 内部会等 goroutine 排空，可能阻塞，
			// 不应持有 sink 锁，避免阻塞其他 Subscribe / unsub。
			found.stop()
		}
	}
}

// ReplayAll 返回 buffer 副本（给新订阅者 replay chunk 序列）。
func (s *sessionSink) ReplayAll() [][]chunk {
	return s.buffer.Replay()
}

// ReplaySince 返回 seq > fromSeq 的 chunk（用于前端带 from_seq 的续传回放）。
func (s *sessionSink) ReplaySince(fromSeq uint64) [][]chunk {
	return s.buffer.ReplaySince(fromSeq)
}

// ActiveMsg 返回正在流式生成中的半条消息。
// ok=true 仅当 buffer 最后一条消息的末尾 Finish==""（仍在流式中）。
func (s *sessionSink) ActiveMsg() (am activeHistoryMsg, ok bool) {
	return s.buffer.ActiveMsg()
}

// ClearBuffered 清空整个 chunk buffer。
//
// client.Emit 完成一轮完整的 LLM-tool-LLM 循环后，buffer 中所有消息
// 都已落盘；清空可防止含 tool_calls 的多消息回合只 drop 最后一条而
// 残留前面消息。在 runChat 的正常完成、cancel、error 三条终止路径各调用一次。
//
// 注意：**不得重置 s.seq**。seq 的契约是跨 emit 单调递增，前端 lastSeq
// 直接跟随收到的 seq，断线续传又按 ReplaySince(fromSeq) 过滤；重试路径
// （finish=retry 后调本函数）若把 seq 归零，重连时 from_seq 会大于回放区里
// 的所有新 chunk，导致失败轮之后的输出被静默过滤。
func (s *sessionSink) ClearBuffered() {
	s.buffer.Clear()
}

// WriterCount 订阅者数量（调试用）。
func (s *sessionSink) WriterCount() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.writers)
}

// 全局注册表：sessionID → sessionSink。
var (
	sinksMu sync.RWMutex
	sinks   = make(map[string]*sessionSink)
)

// getOrCreate 获取或创建 session 的 sink。
func getOrCreate(sessionID string) *sessionSink {
	sinksMu.RLock()
	if s, ok := sinks[sessionID]; ok {
		sinksMu.RUnlock()
		return s
	}
	sinksMu.RUnlock()

	sinksMu.Lock()
	defer sinksMu.Unlock()
	if s, ok := sinks[sessionID]; ok {
		return s
	}
	s := newSessionSink(sessionID)
	sinks[sessionID] = s
	return s
}

// onSinkEvent 是 bty 包注入的 sink 状态变更回调。
// 默认空实现，main 包在 setupChatLogger 后覆盖。
// 签名：func(mesg string, args ...any) —— mesg 是事件名，args 是 k/v 交替字段。
// 调用方必须保证 args 严格按 [key, value, ...] 排列，否则 yal 解析会错位。
var onSinkEvent func(mesg string, args ...any) = func(string, ...any) {}

// onMetaEmit 是 bty 包注入的 meta 事件路由回调。
// EmitMeta 调用它，由 main 包查 session owner uid 并推送给该用户的所有 wsconn。
// 默认空实现，main 包在 setupChatLogger 后覆盖。
var onMetaEmit func(sid string, m metaEvent) = func(string, metaEvent) {}
