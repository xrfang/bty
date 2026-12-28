package serve

import (
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// statusCodeRe 匹配 raw 首行的 HTTP 状态码（如 "529 Service Unavailable"）。
var statusCodeRe = regexp.MustCompile(`^(\d{3})(?:\s|$)`)

// parseStatusCode 提取 raw 首行的 HTTP 状态码，锚定开头第一段，不扫描
// stack trace 中部，避免 PC offset / 地址段中的数字污染分类。
func parseStatusCode(raw string) int {
	m := statusCodeRe.FindStringSubmatch(raw)
	if m == nil {
		return 0
	}
	n, err := strconv.Atoi(m[1])
	if err != nil {
		return 0
	}
	return n
}

// cutStack 截掉 stack trace 段（兼容单/双换行分隔符），返回 JSON 头部。
func cutStack(raw string) string {
	if before, _, ok := strings.Cut(raw, "\nStack trace:"); ok {
		return strings.TrimSpace(before)
	}
	return strings.TrimSpace(raw)
}

// parseErrorBody best-effort 解析 vendor JSON 错误体，返回 (message, request_id)。
// raw 可能是纯 JSON，也可能带首行状态码（SDK 把首行放 FinishReason、JSON 放 Content）。
// 解析失败返回 ("", "")。
func parseErrorBody(raw string) (string, string) {
	head := cutStack(raw)
	if !strings.HasPrefix(head, "{") {
		// 首行可能是状态码（如 "529 Service Unavailable"），JSON 从第二行开始
		if _, rest, ok := strings.Cut(head, "\n"); ok {
			head = cutStack(rest)
		}
	}
	if !strings.HasPrefix(head, "{") {
		return "", ""
	}
	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
		RequestID string `json:"request_id"`
	}
	if json.Unmarshal([]byte(head), &body) != nil {
		return "", ""
	}
	return body.Error.Message, body.RequestID
}

// isHistoryIdxError 判断错误是否来自本地历史索引偏移错位：SDK 按 idx 偏移切片
// jsonl 后解出非法 JSON（偏移偏小则切片为空，报 unexpected end of JSON input）。
func isHistoryIdxError(raw string) bool {
	return strings.Contains(raw, "invalid character") || strings.Contains(raw, "unexpected end of JSON input")
}

// errCategory 分类错误类型，返回 (type, title, message)
// type: "cancel" | "auth" | "rate_limit" | "server" | "max_calls" | "truncated" | "unknown"
// title: 友好的简短描述
// message: 用户可读错误信息（优先取 JSON error.message，否则退化为 "HTTP <code>" 或原始串）
//
// 注意："truncated" 通常由 runChat 内部根据 lengthRetryCount 直接判定，
// errCategory 只在缺少该上下文时兜底返回 "max_calls"。
//
// 检查顺序很重要：cancel 必须在所有数字匹配之前。
// 状态码用 parseStatusCode 锚定首行提取，不扫描整个原始串——stack trace
// 中部的数字（PC offset / 地址段）不会污染分类。
func errCategory(raw string, maxRounds int) (t, title, msg string) {
	msg = raw // 默认：原始消息作为 msg

	// 用户取消或超时（最高优先级）
	if strings.Contains(raw, "context canceled") || strings.Contains(raw, "context deadline exceeded") {
		t = "cancel"
		title = "请求已取消"
		return
	}

	// 按 HTTP 状态码分类
	if sc := parseStatusCode(raw); sc != 0 {
		if m, _ := parseErrorBody(raw); m != "" {
			msg = m
		} else {
			msg = fmt.Sprintf("HTTP %d", sc)
		}
		switch sc {
		case 401:
			t, title = "auth", "API Key 无效或已过期"
		case 403:
			t, title = "auth", "无访问权限"
		case 429:
			t, title = "rate_limit", "请求被限流"
		case 500:
			t, title = "server", "上游服务内部错误"
		case 502, 503:
			t, title = "server", "上游服务暂时不可用"
		case 504:
			t, title = "server", "上游服务超时"
		case 529:
			t, title = "server", "上游服务繁忙"
		default:
			if sc >= 500 {
				t, title = "server", "服务器错误"
			} else if sc >= 400 {
				t, title = "unknown", "请求被拒绝"
			} else {
				t, title = "unknown", "请求失败"
			}
		}
		return
	}
	// 本地历史索引偏移错位时，SDK 按 idx 切片 jsonl 会解出非法 JSON
	if isHistoryIdxError(raw) {
		t, title = "server", "会话历史索引异常"
		msg = "本地历史索引损坏，已尝试自动重建；若仍失败请刷新会话后重试"
		return
	}

	// 最大工具调用次数
	if strings.Contains(raw, "max LLM rounds") {
		t = "max_calls"
		if maxRounds > 0 {
			title = fmt.Sprintf("工具调用轮数超过 %d", maxRounds)
		} else {
			title = "工具调用轮数超限"
		}
		return
	}
	// SDK 上报的异常收尾（ErrAbnormalResponse）：响应非正常结束且无 toolcalls，
	// 典型如厂商流式中断（finish_reason=network_error）。具体原因在 Detail。
	if strings.Contains(raw, "abnormal response termination") {
		t, title = "server", "上游服务连接中断"
		msg = "模型响应异常终止，请重试或稍后再试。"
		return
	}

	// 其他错误（含 no_profile 等配置问题，因为这些通常在请求前就检查了，
	// 半途发生概率极低，统一归为 unknown 即可）
	t = "unknown"
	title = "请求失败"
	return
}

// errCategoryFromVendor 直接使用结构化分类，避免依赖错误文本。
func errCategoryFromVendor(e *VendorError) (t, title, msg string) {
	msg = e.Message
	if msg == "" {
		msg = e.Error()
	}
	switch e.Kind {
	case VendorRateLimit:
		return "rate_limit", "请求被限流", msg
	case VendorAuth:
		title = "API Key 无效或已过期"
		if e.StatusCode == http.StatusForbidden {
			title = "无访问权限"
		}
		return "auth", title, msg
	case VendorServer:
		return "server", "上游服务内部错误", msg
	case VendorQuota:
		return "quota", "账户额度不足", msg
	case VendorTransport, VendorIdleTimeout:
		return "server", "上游服务连接异常", msg
	case VendorCanceled:
		// 仅本地 ctx 取消使用此分类；上游取消按连接故障展示。
		return "server", "上游服务连接中断，已自动恢复仍失败", msg
	default:
		return "unknown", "请求被拒绝", msg
	}
}

// emitChatError 按结构化分类落错误卡；本地取消由调用方单独处理。
func emitChatError(sink *sessionSink, err error, maxRounds int, lengthRetryCount int) {
	t, title, msg := errCategory(err.Error(), maxRounds)
	var reqID string
	// SDK 的 emit 在 defer 里 act.Wrap(err)，act.Error 无 Unwrap 会阻断 errors.As，
	// 必须先解包装才能拿到结构化分类与 request_id。
	unwrapped := stripActWrapper(err)
	if ve, ok := errors.AsType[*VendorError](unwrapped); ok {
		t, title, msg = errCategoryFromVendor(ve)
		reqID = ve.RequestID
	} else {
		_, reqID = parseErrorBody(err.Error())
	}
	if lengthRetryCount > 0 && errors.Is(unwrapped, openai.ErrMaxRoundsExceeded) {
		t = "truncated"
		title = "输出截断重试次数用尽"
		msg = fmt.Sprintf("LLM 输出反复超过 max_tokens 上限，已自动重试 %d 次仍未收敛。请尝试把请求拆小、减少单次输出量，或换用输出更短的模型。", lengthRetryCount)
		reqID = ""
	}
	sink.writeChatError(chatError{Type: t, Title: title, Message: msg, ReqID: reqID, Detail: err.Error()})
}

// truncateChatLogErr 防止上游大错误体灌爆单行日志。
func truncateChatLogErr(err error) string {
	if err == nil {
		return ""
	}
	s := err.Error()
	if len(s) > 512 {
		return s[:512] + "..."
	}
	return s
}

// ensureSession 校验或新建 session。
//   - sid 为空 → 新建（UUID v7 + DB insert + wsSend session 消息，title 留空）
//   - sid 非空 → 校验归属，失败 wsSend error 返回 false

func sessionTitle(sid string) string {
	row := dbop.QueryRow(cf.DB(), "SELECT title FROM sessions WHERE id=? LIMIT 1", sid)
	if row == nil {
		return ""
	}
	return row.Str("title")
}

func ensureSession(uid uint64, sid string, wc *wsConn, ctx context.Context) (string, bool) {
	if sid == "" {
		newSid, err := updateSession(uid, "", "")
		if err != nil {
			wc.send(ctx, "", "error", chatError{Message: err.Error()})
			return "", false
		}
		sid = newSid
		// 发事件前同步落 project home：前端 onNewSession 拿到 home 立即渲染
		// 侧栏 proj 与抽屉 workdir，不等异步 runChat。
		home := ensureImplicitHome(uid, sid)
		wc.send(ctx, sid, "session", sessionInfo{Title: "", Home: home})
	}
	// sid 非空：session 已存在。前端应已通过 listSessions / handleCreateSession
	// 拿到正确的 title，这里不能再发 session 消息 —— 否则前端 use-chat-stream
	// 会按"新建 session"路径走 onNewSession，错误地用 defaultSessionTitle
	// 覆盖 currentSession。
	u := dbop.QueryRow(cf.DB(), "SELECT user_id FROM sessions WHERE id=? LIMIT 1", sid)
	if u == nil || u.Uint("user_id") != uid {
		wc.send(ctx, sid, "error", chatError{Message: "无效的 session"})
		return sid, false
	}
	if _, err := updateSession(uid, sid, ""); err != nil {
		wc.send(ctx, sid, "error", chatError{Message: err.Error()})
		return sid, false
	}
	return sid, true
}

// maybeUpdateTitle title 为空时异步调用 LLM 生成标题，成功改名后通知前端刷新 sidebar。
// m 是本次会话正在使用的主模型。
func maybeUpdateTitle(sid, content string, m *modelInfo) {
	row := dbop.QueryRow(cf.DB(), "SELECT title FROM sessions WHERE id=? LIMIT 1", sid)
	if row == nil {
		return
	}
	if title := row.Str("title"); title != "" {
		return
	}
	// 纯图片/纯 refs 消息没有文本，留待后续有文本的消息触发
	if strings.TrimSpace(content) == "" {
		return
	}
	go generateSessionTitle(sid, content, m)
}

// runChat 执行一次 LLM 调用：bind history → 推流式 chunk → emit 落盘后清 buffer。
//
// ctx 独立于 WS 连接（context.Background()），保证切 tab / 关浏览器不影响 chat。
// chunk / tool 走 sink fan-out 给所有订阅者；错误走 sink.WriteError（自动落 chat error 日志）。
// 本函数结束时统一发一条 "session finished" 日志（reason + duration_ms + model）。
// clientID 为前端生成的消息 id（send 帧 data.id），随消息落盘并在 msg-committed
// 事件中回传；后端注入的 user 消息（插嘴合并取首条 id，其余场景为空）。
// sel 是本轮生成参数（已由 WS send 分支按 帧值 > 会话覆盖 > 全局默认 解析，含全局 prompt）；
// runChat 不再从任何来源（文件 / DB）自行读参数。
func runChat(uid uint64, sid, content, overrideVendor, overrideModel string, sel chatParam, refs []drawerItem, clientID string) {
	start := time.Now()
	chatlog("runChat start", "sid", sid, "uid", uid, "content_len", len(content))
	sink := getOrCreate(sid)
	// runChat 起跑立刻推一次 session-active，让所有 watch 此 sid 的 conn
	// 把 streaming 状态点亮。配合 /api/sessions 的 streaming 字段，能可靠地
	// 覆盖"页面重载 / 切 settings 再回"后 streamingSessions 为空的盲区。
	sink.EmitMeta(metaEvent{Type: "session-active"})
	ctx, cancel := context.WithCancel(context.Background())
	regID := Register(sid, cancel)
	defer Unregister(sid, regID)

	// 消费点 2：runChat 结束后若仍有 pending 插嘴（本轮未被注入），
	// 启动新一轮 runChat 消化——插嘴作为新 ask 落盘，前端收到
	// 新 session-active 后把缓存层插嘴迁移进消息区。
	// 执行顺序（后进先出）：act.Catch → chat-finished → 本 defer → Unregister，
	// 保证 chat-finished（旧轮结束）先发出，再启动新一轮。
	defer func() {
		msgs := DrainPending(sid)
		if len(msgs) == 0 {
			return
		}
		parts := make([]string, 0, len(msgs))
		var refs []drawerItem
		for _, m := range msgs {
			if m.content != "" {
				parts = append(parts, m.content)
			}
			refs = append(refs, m.refs...)
		}
		if len(parts) == 0 && len(refs) == 0 {
			return
		}
		last := msgs[len(msgs)-1]
		// 合并落盘的插嘴只有一条消息一个 seq，client id 取首条，其余插嘴气泡由前端按无 seq 处理。
		// 参数与 vendor/model 同源：取该批最后一条的（消费点 2 以最后一条的选择开新一轮）。
		go runChat(uid, sid, strings.Join(parts, "\n\n"), last.vendor, last.model, last.params, refs, msgs[0].id)
	}()

	// reason 默认 "error"——panic / 早退 / 异常路径的兜底值。
	// cancel 路径覆盖为 "cancel"，正常完成路径覆盖为 OpenAI 的 finish_reason（stop/length/tool_calls）。
	var (
		lastReason       = "error"
		lastModel        string
		lengthRetryCount int // SDK 内部 length 重试次数（用于区分 maxRounds 耗尽根因）
	)
	defer func() {
		dur := time.Since(start).Milliseconds()
		chatlog("session finished", "sid", sid, "uid", uid,
			"reason", lastReason, "model", lastModel, "duration_ms", dur)
		// unread 用奇偶表达"未读+是否异常"二态，避免引入 last_finish_reason 列：
		//   仍有人 watch -> 0（不染色）
		//   没人 watch   -> 1（异常，奇数 -> 粉红）/ 2（正常，偶数 -> 浅绿）
		// sessionManager 写死 unread=1，所以这里走 writeUnread 直写。err 走 chatlog，
		// 不 panic：避免被外层 act.Catch 捕获吞掉后续 EmitMeta。
		unread := 0
		if sink.WriterCount() == 0 {
			switch lastReason {
			case "error", "cancel":
				unread = 1
			default: // stop / length / tool_calls
				unread = 2
			}
		}
		if unread != 0 {
			// 异步落库：unread 是旁路状态，其 DB 写入不得挡在下面的 chat-finished
			// meta 与 pending 插嘴消费前面——同步等待会让用户插嘴延迟发出。
			go func() {
				if err := writeUnread(sid, unread); err != nil {
					chatlog("session unread update failed", "sid", sid, "err", err.Error())
				}
			}()
		}
		sink.EmitMeta(metaEvent{Type: "chat-finished", Title: sessionTitle(sid), Unread: unread, Reason: lastReason})
	}()
	defer act.Catch(func(err error) error {
		if err != nil {
			// runChat 启动早期 panic 兜底分支，cp/client 都未就绪，maxRounds 取 0
			t, title, msg := errCategory(err.Error(), 0)
			_, reqID := parseErrorBody(err.Error())
			// 有插嘴排队时用户意图是继续对话，取消属预期行为，不发错误卡片
			if !(t == "cancel" && HasPending(sid)) {
				sink.writeChatError(chatError{
					Type:    t,
					Title:   title,
					Message: msg,
					ReqID:   reqID,
					Detail:  err.Error(),
				})
			}
		}
		return err
	})

	step := time.Now()
	// 本轮参数由调用方（WS send 分支）解析后传入，这里不再读参数来源，也不叠会话覆盖。
	cp := sel
	// 前端契约：发送时总是带具体 vendor/model；缺省说明无可用模型，
	// GetModelByName 自然报模型不可用。
	m, err := GetModelByName(cf.DB(), uid, overrideVendor, overrideModel)
	act.Assert(err)
	maybeUpdateTitle(sid, content, m)
	chatlog("step vendor", "sid", sid, "model", m.Model, "dur_ms", time.Since(step).Milliseconds())
	step = time.Now()
	// Bind 失败（含删 idx 自愈后仍失败）保持 act.Assert：runChat 外层有
	// act.Catch 兜底，会把它转成会话内可见的 chat error，而不是向进程 panic。
	folder, err := newBoundHistory(uid, sid)
	act.Assert(err)
	// token 统计是旁路聚合：异步执行，它的 DB/文件 IO 不得挡在收尾的
	// chat-finished 与 pending 插嘴消费前面（同步等待会让插嘴延迟发出）。
	defer func() { go syncTokenUsageAndNotify(uid, sid, folder) }()
	// 装饰器在 user 消息落盘时广播 msg-committed（含 raw seq），同时把本轮参数写进
	// 待落盘的 user 消息，两者同源。
	mh := &metaHistory{historySession: folder, sink: sink}
	client, err := newVendorClient(m, sid, openai.WithHistoryManager(mh), openai.WithHttpClient(newClassifiedHTTPClient(chatIdleTimeout)))
	act.Assert(err)
	chatlog("step client", "sid", sid, "dur_ms", time.Since(step).Milliseconds())
	// 当前模型不支持图片时，请求发送前过滤消息中的图片 part，避免 400。
	// 过滤只作用于本次 HTTP 请求，不影响落盘历史；切回多模态模型时图片仍在。
	if m.Image == 0 {
		client.SetRequestMessageFilter(stripImageFromHistory)
	}
	step = time.Now()
	// 落盘快照记用户请求的档位原值，方言映射值只用于下发；快照会被下一轮当作继承基线
	// 原样读回，存映射值会导致读回后二次映射。
	// 温度取稳定局部变量地址，否则温度 0 会被 SDK 的 omitempty 规则省略。
	sentReasoning := resolveReasoning(cp.Reasoning, m.Dialect)
	sentTempPtr := cp.Temperature
	mh.round = &openai.Params{
		Temperature: &sentTempPtr,
		Reasoning:   cp.Reasoning,
		MaxTokens:   cp.MaxTokens,
		MaxRounds:   cp.MaxRounds,
	}
	client.SetModel(m.Model, sentReasoning)
	if cp.MaxTokens > 0 {
		client.SetMaxToken(cp.MaxTokens)
	}
	if cp.MaxRounds > 0 {
		client.SetMaxRounds(cp.MaxRounds)
	}
	sentTemp := any(nil)
	if cp.Temperature > 0 {
		sentTemp = cp.Temperature
	}
	chatlog("chat params", "sid", sid,
		"selected", map[string]any{"temperature": cp.Temperature, "max_tokens": cp.MaxTokens, "max_rounds": cp.MaxRounds, "reasoning": cp.Reasoning},
		"sent", map[string]any{"model": m.Model, "reasoning": sentReasoning, "temperature": sentTemp, "max_tokens": cp.MaxTokens})
	// 空窗期（尚未 picker）发消息：惰性派生隐式 workdir 作为 project home。
	// 不能在建 session 时预插行——空窗期（session_paths 零行）是首次 picker
	// 升级到 git 根的判定依据，且 kind 已删，建会话时无法区分对话/项目容器。
	ensureImplicitHome(uid, sid)

	// 加载 per-session 授权路径（来自 session_paths 表）
	paths := loadSessionPaths(cf.DB(), uid, sid)
	chatlog("session paths loaded", "sid", sid, "home", paths.Home, "rw", len(paths.RW), "ro", len(paths.RO))
	// 物化项目分区索引并清理孤儿分区（索引是 FS 派生缓存，FS 为权威）
	if paths.Home != "" {
		rebuildSkillIndex(paths.Home)
		cleanOrphanScopes()
	}
	hist := filepath.Join(userDataDir(LoginOf(uid)), sid)
	// skill/pref 清单每回合实时渲染，删除/新增即时生效（不写入 prompt.ctx 缓存）
	sys := loadStaticPrompt(hist, cp, paths)
	if seg := renderSkillPrefList(LoginOf(uid), paths.Home); seg != "" {
		sys += "\n\n" + seg
	}
	client.SetSystemPrompt(sys)
	acc := newToolCallAccum(client, sys, hist)
	// 已装载 skill/pref 正文按请求实时增广（不写 history）：skill_load/pref_load 写
	// pref_skill.idx，切换成功后由本闭包重建 pref_skill.ctx 再读；静态 sys 只在回合
	// 起点拼一次，不能作为注入通道。
	client.SetSystemPromptAugmenter(func(s string) string {
		if acc.consumeRebuild() {
			if err := rebuildLoadCtx(LoginOf(uid), paths.Home, sid); err != nil {
				chatlog("pref_skill ctx rebuild failed", "sid", sid, "err", err.Error())
				s += "\n\n⚠ 重建已装载正文失败（系统内部错误），本区内容可能缺失，请把此故障告知用户。"
			}
		}
		if seg := renderLoadedCtx(LoginOf(uid), sid); seg != "" {
			return s + seg
		}
		return s
	})
	client.SetUserMessageAugmenter(func(msg string) string {
		var cc chatCtx
		var hist = filepath.Join(userDataDir(LoginOf(uid)), sid)
		// 实时读取授权路径：隐式 workdir 切换后，本回合注入的上下文即指向新 home
		p := loadSessionPaths(cf.DB(), uid, sid)
		ctx, errs := cc.Build(hist, p)
		for _, e := range errs {
			chatlog(e.Error())
		}
		return ctx + msg
	})
	tools, err := setupToolbox(paths, acc, LoginOf(uid), sid)
	act.Assert(err)
	// 回合结束注销运行态句柄：避免后续写权限变更热更新到已回收的 guard/cfg
	defer clearSessionPerms(sid)
	client.SetTools(tools...)
	chatlog("step tools", "sid", sid, "dur_ms", time.Since(step).Milliseconds())
	lastModel = m.Model
	var streamStarted bool
	client.SetStreamCallback(func(_ int, cc *openai.ChunkChoice) error {
		replying := cc.Delta.Content
		reasoning := cc.Delta.ReasoningContent
		finish := cc.FinishReason
		if ctx.Err() != nil {
			return context.Canceled
		}
		if !streamStarted && (replying != "" || reasoning != "") {
			streamStarted = true
			chatlog("stream start", "sid", sid)
		}
		if replying != "" || reasoning != "" || finish != "" {
			if finish == "length" {
				lengthRetryCount++
				chatlog("length retry", "sid", sid, "count", lengthRetryCount)
			}
			c := chunk{
				Reasoning: reasoning,
				Content:   replying,
				Model:     m.Model,
				Vendor:    m.Vendor,
				Finish:    finish,
			}
			if finish != "" {
				streamStarted = false
				c.Time = time.Now().Unix()
				chatlog("stream finish", "sid", sid, "finish", finish)
			}
			return sink.WriteChunk(c)
		}
		return nil
	})
	client.SetToolCallCallback(makeToolCallCallback(sink, acc))
	// 消费点 1：工具调用轮次，SDK 在工具结果后调用注入点，把插嘴与工具结果
	// 同一轮发给 LLM（随 quest 落盘）。注入后发 interrupt-consumed 通知前端迁移缓存层。
	client.SetMessageInjector(func() []openai.Message {
		// ctx 已取消（用户停止）时不把插嘴注入死轮，留给消费点 2 启动新一轮
		if ctx.Err() != nil {
			return nil
		}
		msgs := DrainPending(sid)
		out := make([]openai.Message, 0, len(msgs))
		for _, m := range msgs {
			msg, err := buildUserMessage(m.content, m.refs, uid, sid, m.id)
			if err != nil {
				chatlog("interrupt build fail", "sid", sid, "err", err.Error())
				continue
			}
			out = append(out, msg)
		}
		if len(out) > 0 {
			sink.EmitMeta(metaEvent{Type: "interrupt-consumed"})
		}
		return out
	})
	msg, err := buildUserMessage(content, refs, uid, sid, clientID)
	if err != nil {
		sink.writeChatError(chatError{
			Type:    "unknown",
			Title:   "消息构建失败",
			Message: err.Error(),
		})
		// 与 Emit 错误路径一致补发 Finish chunk，让前端 handler 收尾，
		// 否则 streaming 卡 true，后续发送被静默丢弃。
		sink.WriteChunk(chunk{Finish: "error", Model: m.Model, Vendor: m.Vendor, Time: time.Now().Unix()})
		sink.ClearBuffered()
		return
	}
	chatlog("emit start", "sid", sid)
	turnStart := time.Now()
	var ans *openai.Message
	ask := msg
	idxHealed := false
	var retry chatRetryTracker
	retryNow := registerRetryNow(sid)
	defer unregisterRetryNow(sid)
	for {
		if cp.Temperature > 0 {
			ans, err = client.Emit(ctx, ask, openai.UseTemperature(cp.Temperature))
		} else {
			ans, err = client.Emit(ctx, ask)
		}
		if err == nil {
			break
		}
		// 本地索引损坏不是厂商错误：不构造 chatRetryAsk、不计入退避，
		// 只强制自愈一次后原样重试；仍失败则如实上报。
		if isHistoryIdxError(err.Error()) {
			if idxHealed {
				break
			}
			idxHealed = true
			if herr := folder.reheal(); herr != nil {
				chatlog("history idx reheal fail", "sid", sid, "err", herr.Error())
				break
			}
			chatlog("history idx reheal ok, retry emit", "sid", sid)
			continue
		}
		plan := retry.plan(err, ctx.Err())
		if !plan.Retry {
			break
		}
		chatlog("emit auto retry", "sid", sid, "retry", retry.total,
			"class", plan.Class, "delay_ms", plan.Delay.Milliseconds(), "err", truncateChatLogErr(err))
		// 丢弃失败尝试的 partial，避免重试内容拼接及实时流与重载历史不一致。
		sink.WriteChunk(chunk{Finish: "retry", Model: m.Model, Vendor: m.Vendor, Time: time.Now().Unix()})
		sink.ClearBuffered()
		sink.writeChatError(chatError{Type: "retry", Title: "请求失败，正在自动重试",
			Message: plan.Detail, Attempt: retry.total, Delay: int(plan.Delay / time.Second)})
		timer := time.NewTimer(plan.Delay)
		waiting := true
		for waiting {
			select {
			case <-ctx.Done():
				timer.Stop()
				err = ctx.Err()
				waiting = false
			case <-retryNow:
				if !timer.Stop() {
					select {
					case <-timer.C:
					default:
					}
				}
				waiting = false
			case <-timer.C:
				waiting = false
			}
		}
		if ctx.Err() != nil {
			err = ctx.Err()
			break
		}
		ask = chatRetryAsk(plan.Class, plan.Detail, retry.total)
	}
	chatlog("emit done", "sid", sid, "dur_ms", time.Since(turnStart).Milliseconds(), "err", truncateChatLogErr(err))
	if err == nil {
		if ans != nil && ans.Usage != nil {
			chatlog("usage", "sid", sid,
				"prompt", ans.Usage.PromptTokens,
				"completion", ans.Usage.CompletionTokens,
				"total", ans.Usage.TotalTokens)
		}
		dbop.Exec(cf.DB(), `UPDATE sessions SET updated=? WHERE id=?`, time.Now().Unix(), sid)
		signalSearchRefresh(uid, sid)
		// 终态任务：本回合正常收尾后把完结 system 经 ProcessHistory 插入尾部
		// assistant(tool_calls) 之前，成为下一轮 procHistory 压缩点，同时保留
		// task_update 调用上下文（含 task_id），用户追问时可凭 task_id 回捞详情。
		// 不经 metaHistory，不触发前端气泡广播。
		if pend := acc.TakePendingFinalize(); pend != "" {
			// 终态 system 成为新压缩点：含正文的 tool 响应若落在其之前，下一轮 procHistory
			// 会把它裁掉；而本回合无 Redirect 不会触发 ctx 重建（acc 每回合新建，标志位无法跨回合）。
			// 故在此直接重建 ctx，使下一轮 sysAug 的 renderLoadedCtx 读到含正文的正文区。
			if rerr := rebuildLoadCtx(LoginOf(uid), paths.Home, sid); rerr != nil {
				chatlog("终态落盘时 pref_skill ctx 重建失败", "sid", sid, "err", rerr.Error())
			}
			ferr := client.ProcessHistory(func(msgs []openai.Message) ([]openai.Message, error) {
				return insertBeforeLastToolCalls(msgs, openai.SystemText(pend)), nil
			})
			if ferr != nil {
				chatlog("终态 system 落盘失败", "sid", sid, "err", ferr)
			} else {
				// 本回合注入的插嘴消息已重写 ctx 基线，而它位于新压缩点之前；下一轮
				// procHistory 只保留新 system 之后的消息，基线判定无变化会丢掉
				// <system-context>，故再清一次缓存强制下一轮重注入。
				acc.clearCtxCache()
			}
		}
	} else {
		// 只有本地 context 被取消才是用户/系统主动停止；上游返回的
		// "context canceled" 是传输故障，已经过自动重试，按错误收尾。
		if ctx.Err() != nil {
			lastReason = "cancel"
			reason := "system"
			if IsUserCanceled(sid, regID) {
				reason = "user"
			}
			chatlog("run canceled", "sid", sid, "reason", reason)
			sink.WriteChunk(chunk{Finish: "cancel", Model: m.Model, Vendor: m.Vendor, Time: time.Now().Unix()})
			// 终止路径调 ClearBuffered：避免切走再切回时 ReplaySince(0) 把已取消的
			// partial 重新推给前端——IsActive 已 false，HTTP 不再返 active 消息，
			// handler 不会按 lastSeq 去重，cancel-partial 会原样 replay 一次。
			sink.ClearBuffered()
			return
		}
		// 非 cancel 的 error：sink.WriteError 会自动记一条 chat error 日志
		// 实际生效的 max rounds：profile 配置值优先，否则取 openai 内部默认值 25
		//（对齐 go.xrfang.cn/openai client.go 中 maxRounds <= 0 时的兜底）
		effectiveMaxRounds := cp.MaxRounds
		if effectiveMaxRounds <= 0 {
			effectiveMaxRounds = 25
		}
		emitChatError(sink, err, effectiveMaxRounds, lengthRetryCount)
		sink.WriteChunk(chunk{Finish: "error", Model: m.Model, Vendor: m.Vendor, Time: time.Now().Unix()})
		sink.ClearBuffered()
		return
	}
	// 正常完成：OpenAI 返回的 finish_reason 即 lastReason。 注意：sink buffer 可能含多条消息，
	// 必须取**最后一条**带 Finish 的 chunk，否则会把首轮的 tool_calls 误当成最终 reason。
	for _, chunks := range sink.ReplayAll() {
		if n := len(chunks); n > 0 && chunks[n-1].Finish != "" {
			lastReason = chunks[n-1].Finish
		}
	}
	sink.ClearBuffered()
}

// loadSessionPaths 加载指定 session 的授权路径集合。
//
// Home 是 session_paths 中 is_home=1 的行（project home；picker 添加目录时写入，
// 首个目录自动成为 home，可换绑）；空窗期（未 picker）为空串。
//
// Sandbox 是该用户跨 session 共享的沙箱 /root，对应 userHomePath(login) =
// <workDir>/users/<login>/sandbox。该路径不再入 session_paths（作为固定抽屉条目由
// listDrawerEntries 注入），这里直接派生，与抽屉展示的 /root 字节级一致。
//
// RW/RO 是 session_paths 各行按 writable 归一化后的两个集合：项目目录与 writable=1 的行进 RW，其余进 RO（落在可写目录之下的 RO 条目被剔除，与 guard 口径对齐）。
//
// 不做去重、不清理：UNIQUE(session_id,path) 已保证幂等；路径失效最坏是 LLM 访问报错。
func loadSessionPaths(db *sql.DB, uid uint64, sid string) sessionPaths {
	// Sandbox: 用户持久沙箱 /root 物理路径，固定派生，不再查表
	sbx := userHomePath(LoginOf(uid))
	// Home: is_home=1 的行（项目目录；空窗期（未 picker）为空串）
	homeRec := dbop.QueryRow(db, `SELECT path FROM session_paths WHERE session_id=? AND is_home=1 LIMIT 1`, sid)
	var home string
	if homeRec != nil {
		home = homeRec.Str("path")
	}
	// 写权限按行自己设定的 writable 分流；项目目录恒可写
	rw := []string{sbx}
	if home != "" {
		rw = append(rw, home)
	}
	var ro []string
	rows := dbop.Query(db, `SELECT path,is_home,writable FROM session_paths WHERE session_id=? ORDER BY path`, sid)
	defer rows.Close()
	for rows.Next() {
		var p string
		var isHome, writable int
		if rows.Scan(&p, &isHome, &writable) != nil {
			continue
		}
		if isHome != 0 || writable != 0 {
			rw = append(rw, p)
		} else {
			ro = append(ro, p)
		}
	}
	// 固定抽屉条目不进 session_paths（见 listDrawerEntries），这里补齐，
	// 保证沙箱授权与抽屉展示一致：会话历史目录总是可读；uploads 目录存在时可读。
	ro = append(ro, userDataDir(LoginOf(uid)))
	if st, err := os.Stat(uploadsDirPath(LoginOf(uid), sid)); err == nil && st.IsDir() {
		ro = append(ro, uploadsDirPath(LoginOf(uid), sid))
	}
	rw = dedupPaths(rw)
	// 祖先可写则子目录的只读不生效：landlock 按最深规则会反过来关掉写权限，
	// 与 guard 的向上匹配口径矛盾，故直接剔除这类 RO 条目。
	kept := make([]string, 0, len(ro))
	for _, p := range dedupPaths(ro) {
		covered := false
		for _, r := range rw {
			if pathWithin(p, r) {
				covered = true
				break
			}
		}
		if !covered {
			kept = append(kept, p)
		}
	}
	return sessionPaths{Home: home, Sandbox: sbx, RW: rw, RO: kept}
}

// ensureImplicitHome 保证会话发消息时具备 project home：无 is_home=1 行时，
// 惰性派生 <workDir>/users/<login>/<sid>/workdir 并写入 session_paths。
// 用户已通过 picker 建立过 home（项目容器）则 no-op。返回 home 路径。
func ensureImplicitHome(uid uint64, sid string) string {
	if row := dbop.QueryRow(cf.DB(), `SELECT path FROM session_paths WHERE session_id=? AND is_home=1 LIMIT 1`, sid); row != nil {
		return row.Str("path")
	}
	// sys.fs_root 非空时默认 workdir 即 fs_root 本身（物理路径，MkdirAll 保证存在）；
	// 用户随后可在 picker 中于 fs_root 内另选目录覆盖。
	workdir := filepath.Join(userDataDir(LoginOf(uid)), sid, "workdir")
	if v := sysFsRoot(cf.DB()); v != "" {
		if p, err := filepath.EvalSymlinks(v); err == nil {
			workdir = p
		}
	}
	act.Assert(os.MkdirAll(workdir, 0755))
	dbop.Exec(cf.DB(), `INSERT OR IGNORE INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, sid, workdir)
	// 隐式 workdir 作为首次 project home 落库后刷新 meta，proj 随 jsonl 归档走。
	// 已在上面 early-return 分支（home 已存在）不刷新：无变化，SetMeta 同值不追加。
	act.Assert(setSessionMeta(uid, sid))
	return workdir
}

// checkOrigin 校验 WebSocket Origin 头，防御浏览器 CSRF 攻击。
// 有 X-Forwarded-Proto（经反代/bridge）时做完整 scheme+host 校验（TLS 场景强制 https/wss）；
// 无 XFP（内网/localhost 直连）时只比对 host，scheme 不参与判定。
func checkOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if origin == "null" {
		return false
	}
	host := r.Header.Get("X-Forwarded-Host")
	if host == "" {
		host = r.Host
	}
	xfp := r.Header.Get("X-Forwarded-Proto")
	if xfp == "" {
		// 仅比对 host，scheme 忽略（http/wss 均可）
		u, err := url.Parse(origin)
		return err == nil && u.Host == host
	}
	return xfp == "https" && (origin == "https://"+host || origin == "wss://"+host)
}

// stripImageFromHistory 过滤消息中的图片 content part。
// 当前模型不支持图片（image=0）时由 RequestMessageFilter 调用，在请求发出前
// 过滤消息列表，不影响落盘历史。只剔除 image_url part，保留同条消息的文本；
// 纯图片消息整条丢弃。
func stripImageFromHistory(msgs []openai.Message) ([]openai.Message, error) {
	out := make([]openai.Message, 0, len(msgs))
	for _, m := range msgs {
		if len(m.Content) == 0 {
			out = append(out, m)
			continue
		}
		parts := m.Content[:0] // 原地过滤，复用底层数组
		for _, cp := range m.Content {
			if cp.Type == "image_url" {
				continue
			}
			parts = append(parts, cp)
		}
		if len(parts) == 0 {
			continue // 纯图片消息整条丢弃
		}
		m.Content = parts
		out = append(out, m)
	}
	return out, nil
}

// buildUserMessage 把用户文本 + 图片引用列表组装成 OpenAI 多模态 Message。
// clientID 写入 Message.ID：仅随 jsonl 落盘（请求路径 Verbatim 会滤掉，不发给 provider）。
func buildUserMessage(content string, refs []drawerItem, uid uint64, sid, clientID string) (openai.Message, error) {
	var msg openai.Message
	if content != "" {
		msg = openai.UserText(content)
	}
	msg.ID = clientID
	msg.Role = "user"
	for _, ref := range refs {
		path, err := resolveImagePath(uid, sid, ref.RelPath)
		if err != nil {
			return openai.Message{}, err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return openai.Message{}, fmt.Errorf("read image %s: %w", path, err)
		}
		mime := mimeByExt(filepath.Ext(ref.RelPath))
		if !allowedImageMime(mime) {
			return openai.Message{}, fmt.Errorf("image mime %s not allowed", mime)
		}
		b64 := base64.StdEncoding.EncodeToString(raw)
		dataURL := "data:" + mime + ";base64," + b64
		imgMsg := openai.UserImage(dataURL, "")
		if len(imgMsg.Content) > 1 {
			msg.Content = append(msg.Content, imgMsg.Content[1])
		}
	}
	return msg, nil
}

// resolveImagePath 校验并返回上传图片的磁盘路径，防路径穿越。
// 安全模型：uid 来自 token 验证、sid 来自 sessionOwned 校验、relpath 为空/绝对路径/
// 含 .. 一律拒绝，再经 Clean + 前缀检查确保落在当前 session 的 uploads 目录内。
func resolveImagePath(uid uint64, sid string, relpath string) (string, error) {
	if relpath == "" || filepath.IsAbs(relpath) || strings.Contains(relpath, "..") {
		return "", fmt.Errorf("invalid image ref path: %s", relpath)
	}
	uploadsBase := filepath.Join(userDataDir(LoginOf(uid)), sid, "uploads")
	full := filepath.Join(uploadsBase, relpath)
	clean := filepath.Clean(full)
	if clean != full || !strings.HasPrefix(clean, uploadsBase+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid image ref path: %s", relpath)
	}
	return clean, nil
}

// mimeByExt 按扩展名返回 MIME 类型。
func mimeByExt(ext string) string {
	switch strings.ToLower(ext) {
	case ".png":
		return "image/png"
	case ".jpg", ".jpeg":
		return "image/jpeg"
	case ".webp":
		return "image/webp"
	case ".gif":
		return "image/gif"
	}
	return "application/octet-stream"
}

// allowedImageMime 判断 MIME 是否在图片白名单内。
func allowedImageMime(mime string) bool {
	switch mime {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return true
	}
	return false
}

// syncTokenUsage 从 jsonl 同步本 session 的新增 usage 记录到 DB。
// 用 MAX(unix_secs) 做 watermark，INSERT OR IGNORE + UNIQUE 约束兜底防重。
func syncTokenUsage(db *sql.DB, sid string, mgr history.Manager) {
	defer act.Catch(nil)
	var watermark int64
	row := db.QueryRow("SELECT COALESCE(MAX(unix_secs),0) FROM token_usage WHERE session_id=?", sid)
	dbop.Scan(row, &watermark)
	msgs, err := mgr.Load()
	act.Assert(err)
	// 批量走单事务：逐条 autocommit 会为每条消息各做一次 fsync，
	// 长会话下累积成秒级延迟，并长时间占着 DB 写锁（其它写入撞 BUSY）。
	tx, done := dbop.Begin(db)
	defer done(nil)
	for _, msg := range msgs {
		if msg.Role != "assistant" || msg.Usage == nil || msg.UnixSecs <= watermark {
			continue
		}
		var cached, reasoning int64
		if msg.Usage.PromptTokensDetails != nil {
			cached = msg.Usage.PromptTokensDetails.CachedTokens
		}
		if msg.Usage.CompletionTokensDetails != nil {
			reasoning = msg.Usage.CompletionTokensDetails.ReasoningTokens
		}
		dbop.Exec(tx, `INSERT OR IGNORE INTO token_usage (session_id,vendor,model,
		    prompt_tokens,cached_tokens,completion_tokens,reasoning_tokens,unix_secs)
			VALUES (?,?,?,?,?,?,?,?)`, sid, msg.Vendor, msg.Model, msg.Usage.PromptTokens,
			cached, msg.Usage.CompletionTokens, reasoning, msg.UnixSecs)
	}
}

// syncTokenUsageAndNotify 同步 usage 后重算 ctx_pct 并推 ctx-pct meta，
// 前端直接回写该会话占用率，不再靠固定延时后的整列表刷新。
func syncTokenUsageAndNotify(uid uint64, sid string, mgr history.Manager) {
	defer act.Catch(nil)
	syncTokenUsage(cf.DB(), sid, mgr)
	if pct := sessionCtxPct(cf.DB(), sid, modelContextSizes(cf.DB(), uid)); pct >= 0 {
		getOrCreate(sid).EmitMeta(metaEvent{Type: "ctx-pct", CtxPct: &pct})
	}
}

// loadStaticPrompt 读取或构造并缓存静态系统提示词。session 启动时一次性计算，
// 后续 runChat 直接复用 prompt.ctx。skill/pref 清单已拆出，由 runChat 每回合
// 动态拼装；本函数只缓存静态部分（atlas 索引快照 + MaxTokens + 基线行为约定）。
func loadStaticPrompt(hist string, cp chatParam, paths sessionPaths) string {
	promptCtx := filepath.Join(hist, "prompt.ctx")
	if data, _ := os.ReadFile(promptCtx); len(data) > 0 {
		return migrateStaticPrompt(promptCtx, string(data))
	}
	var sb strings.Builder
	sb.WriteString(cp.Prompt)
	segs := []string{}
	if paths.Home != "" {
		segs = append(segs, summarizeProject(paths.Home))
	}
	for _, seg := range segs {
		if seg != "" {
			sb.WriteString("\n\n")
			sb.WriteString(seg)
		}
	}
	sb.WriteString("\n# 重要提示\n\n")
	fmt.Fprintf(&sb, "- 你每次可输出的token数量是**%d**，请注意不要超出否则会被系统截断，", cp.MaxTokens)
	sb.WriteString("尤其是在调用工具的时候，如果参数过大，截断后会导致非法JSON，无法执行！\n")
	final := sb.String()
	_ = os.WriteFile(promptCtx, []byte(final), 0644)
	return final
}

// migrateStaticPrompt 兼容旧格式 prompt.ctx：commit 897eb2b 之前写入的文件在
// "# 重要提示" 之前内嵌了当时的 skill/pref 清单（"## 可用 skill / pref 清单" 段），
// 原样返回会导致清单重复（过期一份 + 尾部动态一份）。检测到该段则剔除
// （连同其后的空行），重写文件并返回清理后的内容；新格式原样返回。
func migrateStaticPrompt(path, data string) string {
	const marker = "## 可用 skill / pref 清单"
	before, _, ok := strings.Cut(data, marker)
	if !ok {
		return data
	}
	cleaned := before
	cleaned = strings.TrimRight(cleaned, "\n") + "\n"
	_ = os.WriteFile(path, []byte(cleaned), 0644)
	return cleaned
}

// renderSkillPrefList 渲染清单区：skill（项目分区优先，含未 shadow 的全局条目）
// 与 pref 合并渲染。rank 只用于超限截断的取舍（rank 升序、name 破平取前 50）；
// 渲染顺序由 kind 显式序（skill 先、pref 后）+ name 升序决定，与 rank/usage 无关，
// 故条目集合与 kind+name 稳定时顺序稳定。
func renderSkillPrefList(login, workdir string) string {
	type entry struct {
		kind    string
		name    string
		desc    string
		rank    int64
		updated int64
	}
	var all []entry
	for _, it := range listSkillsIn(workdir) {
		all = append(all, entry{"skill", it.Name, it.Description, it.Rank, it.Updated})
	}
	for _, it := range listPrefs(prefScope(login)) {
		desc := it.Title
		if it.Source == "shared" {
			// 共享条目标注来源；overridden 条目描述已取本人副本，不再标注
			desc += "（来自 admin）"
		}
		all = append(all, entry{"pref", it.Name, desc, it.Rank, it.Updated})
	}
	if len(all) == 0 {
		return ""
	}
	// 第一段：按 rank 升序、name 破平选出截断集合
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].rank != all[j].rank {
			return all[i].rank < all[j].rank
		}
		return all[i].name < all[j].name
	})
	if len(all) > 50 {
		all = all[:50]
	}
	// 第二段：渲染顺序按 kind 显式序（skill 先、pref 后）+ name 升序，
	// 不用字面字典序，否则 pref < skill 会翻转分组
	sort.SliceStable(all, func(i, j int) bool {
		if all[i].kind != all[j].kind {
			return all[i].kind == "skill"
		}
		return all[i].name < all[j].name
	})
	var sb strings.Builder
	sb.WriteString("## 可用 skill / pref 清单\n\n")
	sb.WriteString("以下条目的正文若不在上下文中，可调用 skill_load 或 pref_load 装载：正文随工具返回（本回合立即可读），下次任务切换后进入系统提示词。\n")
	for _, e := range all {
		if e.desc != "" {
			fmt.Fprintf(&sb, "- %s: %s\n", e.name, e.desc)
		} else {
			fmt.Fprintf(&sb, "- %s\n", e.name)
		}
	}
	return sb.String()
}

// renderLoadedCtx 渲染已装载 skill/pref 正文区：读会话级 pref_skill.ctx（JSONL，按装载
// 动作时间序追加，skill 与 pref 混排不分区间）并还原为 markdown 小节，文件不存在或
// 无有效条目时返回空串（不输出空区标题）；坏行跳过并记 chatlog。
// 非 NotExist 的读错误 fail fast：输出显式告警段代替正文区（不打断本回合）。
func renderLoadedCtx(login, sid string) string {
	data, err := os.ReadFile(loadCtxPath(login, sid))
	if err != nil {
		if !os.IsNotExist(err) {
			chatlog("pref_skill.ctx read failed", "sid", sid, "err", err.Error())
			return "\n\n## 已装载 skill / pref 正文\n\n⚠ 读取已装载正文失败（系统内部错误），本区内容缺失，请把此故障告知用户。\n"
		}
		return ""
	}
	var sb strings.Builder
	for ln := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(ln) == "" {
			continue
		}
		var e loadCtxEntry
		if err := json.Unmarshal([]byte(ln), &e); err != nil {
			chatlog("pref_skill.ctx bad line", "sid", sid, "err", err.Error())
			continue
		}
		fmt.Fprintf(&sb, "\n### %s: %s\n\n%s\n", e.Kind, e.Name, e.Body)
		if e.Kind == "skill" && len(e.Files) > 0 {
			fmt.Fprintf(&sb, "\n附件（可用 skill_load(name, file=…) 读取）：%s\n", strings.Join(e.Files, ", "))
		}
	}
	if sb.Len() == 0 {
		return ""
	}
	return "\n\n## 已装载 skill / pref 正文\n\n> 本区由 skill_load / pref_load 装载记录在任务切换点重建，按装载顺序排列，同一条目只出现一次。\n\n" + sb.String()
}
