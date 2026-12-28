package serve

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
)

// taskIDPattern 匹配消息中引用的任务 ID。
var taskIDPattern = regexp.MustCompile(`task-[0-9a-f]+`)

// maxTitleLen 是自动生成标题的最大长度（按 rune 计）。
const maxTitleLen = 50

// titleRetryInterval 是标题生成失败后的重试间隔，抽成变量便于测试改小。
var titleRetryInterval = time.Minute

// titleRetryMax 是标题生成的最大尝试次数。
const titleRetryMax = 5

// titleInFlight 记录正在生成标题的 session，避免后台重试与点击兜底重复生成。
var titleInFlight = struct {
	mu sync.RWMutex
	m  map[string]bool
}{m: make(map[string]bool)}

// tryAcquireTitle 尝试占用 sid 的标题生成权；已被占用返回 false。
func tryAcquireTitle(sid string) bool {
	titleInFlight.mu.Lock()
	defer titleInFlight.mu.Unlock()
	if titleInFlight.m[sid] {
		return false
	}
	titleInFlight.m[sid] = true
	return true
}

// releaseTitle 释放 sid 的标题生成权。
func releaseTitle(sid string) {
	titleInFlight.mu.Lock()
	defer titleInFlight.mu.Unlock()
	delete(titleInFlight.m, sid)
}

// resolveTitleModel 返回本轮标题生成应使用的模型：优先当前会话最新（用户选择）的模型，
// 取不到（无记录 / 查询失败）时回退到调用方传入的 fallback。
// 这样首轮模型配置错误（URL 错 / 无额度）后，用户切到可用模型再发消息，
// 后台重试会改用新模型，而不是一直钉在坏模型上。
func resolveTitleModel(sid string, fallback *modelInfo) *modelInfo {
	if lm, ok := SessionModel(sid); ok {
		if uid := sessionOwner(sid); uid != 0 {
			if m, err := GetModelByName(cf.DB(), uid, lm.Vendor, lm.Name); err == nil && m != nil {
				return m
			}
		}
	}
	return fallback
}

// generateSessionTitle 异步为 session 生成 LLM 标题，失败按间隔重试，最多 titleRetryMax 次。
// 每轮开头检查 title 是否仍为空：非空说明用户已手工改名，退出。成功写 DB + meta + title-changed。
// 每轮也重新解析模型（见 resolveTitleModel），跟随用户最新选择的模型。
func generateSessionTitle(sid string, content string, m *modelInfo) {
	if !tryAcquireTitle(sid) {
		return
	}
	defer releaseTitle(sid)

	// 防御：空内容不生成
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}

	fallback := m
	for attempt := range titleRetryMax {
		// 失败后隔 titleRetryInterval 再试；首轮不等待
		if attempt > 0 {
			time.Sleep(titleRetryInterval)
		}
		// 每轮重新读 title：非空即用户已手工设置，放弃覆盖
		row := dbop.QueryRow(cf.DB(), "SELECT title FROM sessions WHERE id=? LIMIT 1", sid)
		if row == nil {
			return
		}
		if cur := row.Str("title"); cur != "" {
			return
		}

		// 每轮重新解析模型：优先当前会话最新（用户选择）的模型，
		// 避免首轮模型配置错误后一直钉在坏模型上重试。
		m := resolveTitleModel(sid, fallback)

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		client, err := newVendorClient(m, sid)
		if err != nil {
			cancel()
			chatlog("title client fail", "sid", sid, "err", err.Error())
			getOrCreate(sid).EmitMeta(metaEvent{Type: "title-failed", Message: "无法连接模型服务"})
			continue
		}
		def := getSystemTaskDef("title")
		client.SetModel(m.Model, resolveReasoning(def.Reasoning, m.Dialect))
		client.SetMaxToken(def.MaxTokens)
		client.SetMaxRounds(def.MaxRounds)
		client.SetSystemPrompt(def.Prompt)
		// emit 前记录任务参数与实际发往 LLM 的值
		chatlog("title params", "sid", sid,
			"db", fmt.Sprintf("temp=%v max_tokens=%d max_rounds=%d reasoning=%s", def.Temperature, def.MaxTokens, def.MaxRounds, def.Reasoning),
			"llm", fmt.Sprintf("model=%s reasoning=%s", m.Model, resolveReasoning(def.Reasoning, m.Dialect)))

		// 明确告诉模型这是用户消息，要求生成标题
		userPrompt := "用户消息：\n" + content + "\n\n请根据以上用户消息生成一个简短的标题。"
		// 消息中引用了任务 ID 时，注入任务标题/描述帮助生成更准确的标题；查不到则静默降级
		if tid := taskIDPattern.FindString(content); tid != "" {
			if d, _, _, err := tasksStore.Detail(tid); err == nil && d.Title != "" {
				userPrompt += "\n\n该消息关联的任务信息：\n任务标题：" + d.Title + "\n任务描述：" + d.Description
			}
		}
		ans, err := client.Emit(ctx, openai.UserText(userPrompt), openai.UseTemperature(def.Temperature))
		cancel()
		if err != nil {
			chatlog("title generate fail", "sid", sid, "err", err.Error())
			getOrCreate(sid).EmitMeta(metaEvent{Type: "title-failed", Message: "标题生成失败"})
			continue
		}

		title := extractTitleText(ans)
		if title == "" {
			chatlog("title empty", "sid", sid)
			getOrCreate(sid).EmitMeta(metaEvent{Type: "title-failed", Message: "标题生成失败"})
			continue
		}

		if _, err := updateSession(0, sid, title); err != nil {
			chatlog("title update fail", "sid", sid, "err", err.Error())
			getOrCreate(sid).EmitMeta(metaEvent{Type: "title-failed", Message: "标题保存失败"})
			continue
		}
		// title 随 history.jsonl 归档走；meta 写失败只记日志，不影响改名主流程
		if err := setSessionMeta(sessionOwner(sid), sid); err != nil {
			chatlog("title meta fail", "sid", sid, "err", err.Error())
		}
		getOrCreate(sid).EmitMeta(metaEvent{Type: "title-changed", Title: title})
		chatlog("title generated", "sid", sid, "title", title, "model", m.Model, "vendor", m.Vendor)
		return
	}
}

// extractTitleText 从 LLM 返回消息中提取纯文本标题并截断；会去除 <think> reasoning 块。
func extractTitleText(ans *openai.Message) string {
	if ans == nil {
		return ""
	}
	var sb strings.Builder
	for _, cp := range ans.Content {
		if cp.Type == "text" {
			sb.WriteString(cp.Text)
		}
	}
	title := stripThinkTags(strings.TrimSpace(sb.String()))
	// 去除可能包裹的引号
	title = strings.Trim(title, `"'`)
	if title == "" {
		return ""
	}
	// 单句，取第一行
	if i := strings.IndexByte(title, '\n'); i >= 0 {
		title = title[:i]
	}
	title = strings.TrimSpace(title)
	if title == "" {
		return ""
	}
	// 按 rune 截断
	if utf8.RuneCountInString(title) > maxTitleLen {
		runes := []rune(title)
		title = string(runes[:maxTitleLen])
	}
	return title
}

// stripThinkTags 去除内容中的 <think>...</think> 块（防御性处理 reasoning 输出）。
func stripThinkTags(s string) string {
	for {
		start := strings.Index(s, "<think>")
		if start < 0 {
			break
		}
		end := strings.Index(s[start:], "</think>")
		if end < 0 {
			s = strings.TrimSpace(s[:start])
			break
		}
		s = strings.TrimSpace(s[:start] + s[start+end+8:])
	}
	return s
}

// silentGenerateTitle 点击会话时的静默兜底：只跑一轮、不发 title-failed toast、不重试。
// 与后台重试共用 in-flight 去重；失败仅记日志，title 仍空，下次点击再触发。
func silentGenerateTitle(uid uint64, sid, content string) {
	if !tryAcquireTitle(sid) {
		return
	}
	defer releaseTitle(sid)
	content = strings.TrimSpace(content)
	if content == "" {
		return
	}
	// 非空说明已生成或用户已手工改名，放弃覆盖
	row := dbop.QueryRow(cf.DB(), "SELECT title FROM sessions WHERE id=? LIMIT 1", sid)
	if row == nil || row.Str("title") != "" {
		return
	}
	// 会话最后使用的模型（发送即权威）；重启丢失可接受，后台重试兜底
	lm, ok := SessionModel(sid)
	if !ok {
		return
	}
	m, err := GetModelByName(cf.DB(), uid, lm.Vendor, lm.Name)
	if err != nil {
		chatlog("title silent model fail", "sid", sid, "err", err.Error())
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	client, err := newVendorClient(m, sid)
	if err != nil {
		chatlog("title silent client fail", "sid", sid, "err", err.Error())
		return
	}
	def := getSystemTaskDef("title")
	client.SetModel(m.Model, resolveReasoning(def.Reasoning, m.Dialect))
	client.SetMaxToken(def.MaxTokens)
	client.SetMaxRounds(def.MaxRounds)
	client.SetSystemPrompt(def.Prompt)
	userPrompt := "用户消息：\n" + content + "\n\n请根据以上用户消息生成一个简短的标题。"
	if tid := taskIDPattern.FindString(content); tid != "" {
		if d, _, _, err := tasksStore.Detail(tid); err == nil && d.Title != "" {
			userPrompt += "\n\n该消息关联的任务信息：\n任务标题：" + d.Title + "\n任务描述：" + d.Description
		}
	}
	ans, err := client.Emit(ctx, openai.UserText(userPrompt), openai.UseTemperature(def.Temperature))
	if err != nil {
		chatlog("title silent generate fail", "sid", sid, "err", err.Error())
		return
	}
	title := extractTitleText(ans)
	if title == "" {
		chatlog("title silent empty", "sid", sid)
		return
	}
	if _, err := updateSession(0, sid, title); err != nil {
		chatlog("title silent update fail", "sid", sid, "err", err.Error())
		return
	}
	if err := setSessionMeta(sessionOwner(sid), sid); err != nil {
		chatlog("title silent meta fail", "sid", sid, "err", err.Error())
	}
	getOrCreate(sid).EmitMeta(metaEvent{Type: "title-changed", Title: title})
	chatlog("title generated silent", "sid", sid, "title", title, "model", m.Model)
}

// firstUserText 取会话首条真实 user 消息文本（剥离 system-context），供点击兜底生成标题用。
// 合成消息（Origin 非空）跳过；取不到返回空串，由调用方静默放弃。
func firstUserText(hs *historySession) string {
	for _, e := range hs.List("user") {
		msgs, err := hs.Range(e.Index, 1)
		if err != nil || len(msgs) == 0 || msgs[0].Origin != "" {
			continue
		}
		text := stripSystemContext(messageText(msgs[0]))
		if text = strings.TrimSpace(text); text != "" {
			return text
		}
	}
	return ""
}
