package serve

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"go.xrfang.cn/openai"
)

// toolCallAccum session 级任务沉淀累积器：hook 在 task_next_step before 阶段锚定
// 当前活跃任务，其后 fs_*/sandbox 成功调用的目标（文件路径/命令）去重累积到该任务名下。
// 并发安全：SDK 契约下并行 tool call 事件来自不同 goroutine，mu 保护全部读写。
type toolCallAccum struct {
	mu     sync.Mutex
	cur    string                     // 当前活跃 task_id（task_next_step before 阶段维护）
	byTask map[string]map[string]bool // task_id → 去重目标集合
	client *openai.Client             // Redirect 用（aux_chat 装配）
	sys    string                     // 静态系统提示词（loadStaticPrompt 产物）
	hist   string                     // 会话目录（清空 ctx 缓存用）
	pend   string                     // 待落盘的终态完结 system（Finalize 挂起，回合末取走）
	// 切换成功后置位，下一轮请求组装时重建已装载正文 ctx（mu 保护）
	needRebuild bool
}

func newToolCallAccum(client *openai.Client, sys, hist string) *toolCallAccum {
	return &toolCallAccum{
		byTask: map[string]map[string]bool{},
		client: client,
		sys:    sys,
		hist:   hist,
	}
}

// observe hook 入口：task_next_step before 解析 task_id 更新锚点（归属锚点）；
// 其他工具 after 阶段提取目标累积。task_* 自身不进沉淀。
func (a *toolCallAccum) observe(evt openai.ToolCallEvent) {
	if strings.HasPrefix(evt.Name, "task_") {
		if evt.Name == "task_next_step" && evt.Stage == "before" {
			var args struct {
				TaskID string `json:"task_id"`
			}
			if json.Unmarshal([]byte(evt.Arguments), &args) == nil && args.TaskID != "" {
				a.mu.Lock()
				a.cur = args.TaskID
				a.mu.Unlock()
			}
		}
		return
	}
	if evt.Stage != "after" {
		return
	}
	// 成功判定复用 toolStatus：非 success（含 warn）不沉淀
	if status, _, _ := toolStatus(evt.Name, evt.Results); status != "success" {
		return
	}
	target, ok := extractTarget(evt.Name, evt.Arguments)
	if !ok {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cur == "" {
		return
	}
	set := a.byTask[a.cur]
	if set == nil {
		set = map[string]bool{}
		a.byTask[a.cur] = set
	}
	set[target] = true
}

// extractTarget 从工具参数提取沉淀目标：fs_* 系列 → path，sandbox → command。
func extractTarget(name, arguments string) (string, bool) {
	var args struct {
		Path    string `json:"path"`
		Command string `json:"command"`
	}
	if json.Unmarshal([]byte(arguments), &args) != nil {
		return "", false
	}
	switch {
	case strings.HasPrefix(name, "fs_") && args.Path != "":
		return args.Path, true
	case name == "sandbox" && args.Command != "":
		return "sandbox: " + args.Command, true
	}
	return "", false
}

// Sink 返回该任务累积的去重目标快照（排序后）。
func (a *toolCallAccum) Sink(taskID string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := make([]string, 0, len(a.byTask[taskID]))
	for t := range a.byTask[taskID] {
		out = append(out, t)
	}
	sort.Strings(out)
	return out
}

// Redirect 实现 task.TaskAccum：system = 静态提示词 + 任务全景段落，agent = 极简载体消息。
// 重发 system message 使历史在最后一条 system 处截断，此前带 <system-context> 的
// user 消息消失；极简载体消息（agent 角色，usrAug 同样生效）是动态上下文唯一的
// 重注入通道，故清 ctx 缓存（见 clearCtxCache）让该消息上重新注入授权路径、目录树与工作模式。
func (a *toolCallAccum) Redirect(taskSys, agent string) error {
	a.mu.Lock()
	client, sys := a.client, a.sys
	a.mu.Unlock()
	if client == nil {
		return errors.New("redirect: client 未装配")
	}
	a.clearCtxCache()
	if err := client.Redirect(openai.SystemText(sys+"\n\n"+taskSys), openai.AgentText(agent)); err != nil {
		return err
	}
	// 仅在 Redirect 成功后置位：这是「切换确实发生」的精确信号
	a.mu.Lock()
	a.needRebuild = true
	a.mu.Unlock()
	return nil
}

// consumeRebuild 取走并清除重建标志：切换成功后下一轮首次请求组装时消费一次。
func (a *toolCallAccum) consumeRebuild() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.needRebuild
	a.needRebuild = false
	return v
}

// TailExchange 实现 task.TaskAccum：从历史末尾向前找最后一条用户文本消息
// 与最后一条 assistant 文本消息（跳过 tool_calls 轮与 agent 驱动消息），
// 供 task_next_step 重定向时注入全景，弥补上下文截断造成的用户意图丢失。
func (a *toolCallAccum) TailExchange() (string, string) {
	a.mu.Lock()
	client := a.client
	a.mu.Unlock()
	if client == nil {
		return "", ""
	}
	msgs, err := client.HistoryManager().Range(-80, 0)
	if err != nil {
		return "", ""
	}
	var user, asst string
	for i := len(msgs) - 1; i >= 0 && (user == "" || asst == ""); i-- {
		var b strings.Builder
		for _, p := range msgs[i].Content {
			if p.Type == "text" {
				b.WriteString(p.Text)
			}
		}
		txt := strings.TrimSpace(b.String())
		if txt == "" {
			continue
		}
		switch msgs[i].Role {
		case "user":
			if user == "" {
				user = txt
			}
		case "assistant":
			// 纯 tool_calls 轮无文本，已被 txt=="" 过滤
			if asst == "" {
				asst = txt
			}
		}
	}
	return user, asst
}

// Finalize 实现 task.TaskAccum：挂起终态完结段落，由本回合 Emit 正常返回后落盘到历史
// 尾部，成为下一轮 procHistory 压缩点。同回合多个任务终态时分段累积，互不覆盖。
// 同步清 ctx 缓存，使下一轮 user 消息重注入路径、目录树与工作模式。
func (a *toolCallAccum) Finalize(taskSys string) error {
	a.clearCtxCache()
	seg := a.sys + "\n\n" + taskSys
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.pend != "" {
		a.pend += "\n\n"
	}
	a.pend += seg
	return nil
}

// insertBeforeLastToolCalls 将 sys 插入最后一条带 tool_calls 的 assistant 消息之前，
// 使完结 system 成为压缩点时仍保留 task_update 调用上下文；无 tool_calls 时追加尾部。
func insertBeforeLastToolCalls(msgs []openai.Message, sys openai.Message) []openai.Message {
	idx := -1
	for i, msg := range slices.Backward(msgs) {
		if msg.Role == "assistant" && len(msg.ToolCalls) > 0 {
			idx = i
			break
		}
	}
	if idx < 0 {
		return append(msgs, sys)
	}
	out := make([]openai.Message, 0, len(msgs)+1)
	out = append(out, msgs[:idx]...)
	out = append(out, sys)
	out = append(out, msgs[idx:]...)
	return out
}

// TakePendingFinalize 取走并清空待落盘段落；无则返回空串。
// TakePendingFinalize 取走并清空待落盘段落；无则返回空串。
func (a *toolCallAccum) TakePendingFinalize() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := a.pend
	a.pend = ""
	return s
}

// clearCtxCache 删除 path.ctx / tree.ctx，让 chatCtx.Build 基线归零，使下一轮在重注入载体
func (a *toolCallAccum) clearCtxCache() {
	a.mu.Lock()
	hist := a.hist
	a.mu.Unlock()
	for _, name := range []string{"path.ctx", "tree.ctx"} {
		if err := os.Remove(filepath.Join(hist, name)); err != nil && !os.IsNotExist(err) {
			chatlog("清除 ctx 缓存失败", "file", name, "err", err)
		}
	}
}
