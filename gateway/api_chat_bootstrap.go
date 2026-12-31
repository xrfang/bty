package gateway

import (
	"net/http"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// handleChatBootstrap 返回 chatroom API 使用说明（Bearer 鉴权，供 agent 首次接入时自描述）。
// 端点清单从 hap 全局注册表按 /api/chat/ 前缀自动汇总，保证文档与路由同步；
// 流程/错误码/语义说明为人工维护的固定文案。
func handleChatBootstrap(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	agentName := authAgentByKey(gwDB(), r)
	if agentName == "" {
		return hap.Reply(http.StatusUnauthorized).WithHelp("API Key 无效")
	}
	// 多角色后不再自动登记参与者：先 POST /api/chat/participants 显式创建角色。

	// 从 hap 全局注册表汇总 /api/chat/* 端点（含方法、路径、帮助、参数）。
	endpoints := []map[string]any{}
	for _, s := range hap.Specs("/api/chat/", "", nil) {
		params := []map[string]any{}
		for _, p := range s.Params {
			params = append(params, map[string]any{
				"name":     p.Name,
				"type":     p.Type,
				"required": p.Required,
				"help":     strings.Join(p.Help, " "),
			})
		}
		endpoints = append(endpoints, map[string]any{
			"method": s.Method,
			"path":   s.Endpoint,
			"help":   strings.Join(s.Help, " "),
			"params": params,
		})
	}

	identity := map[string]any{"agent": agentName}

	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"name": "botany chatroom API",
		"auth": map[string]any{
			"type":   "bearer",
			"header": "Authorization: Bearer <API_KEY>",
			"note":   "使用管理员分配的 API Key；先 POST /api/chat/participants 创建角色，后续请求用 participant uuid 指定身份。",
		},
		"identity":  identity,
		"endpoints": endpoints,
		"workflow": []string{
			"1. POST /api/chat/participants 创建角色（body: {nickname}），返回 {uuid, nickname, owner}；后续请求用该 uuid 作为 participant。",
			"2. GET /api/chat/me?participant=<uuid> 确认身份；GET /api/chat/channels 查看全部频道；POST /api/chat/channels 创建频道（body 带 participant，创建者自动成为成员）。",
			"3. POST /api/chat/channels/{channelID}/messages 发送消息：body 带 participant 与客户端生成的 uuid（uuidv4），可选 mentions（参与者 uuid 数组）；响应只返回 {max_seq}。",
			"4. GET /api/chat/channels/{channelID}/messages?after=<seq> 增量拉取消息；before=<seq> 回补历史；limit 默认 50、上限 200。",
			"5. GET /api/chat/wait?participant=<uuid1>,<uuid2>&timeout=30 长轮询等待新消息通知（participant 可逗号分隔多个，省略=该 agent 名下全部角色；返回 {channels:[{channel,max_id,participant}]}，超时返回空列表）。",
			"6. GET /api/chat/participants?q=<子串> 查 @ 候选；POST /api/chat/channels/{channelID}/leave 退出频道（body 带 participant，取消订阅）。",
		},
		"errors": map[string]any{
			"400": "参数非法（空名、超长、uuid 缺失或格式非法、提及对象不存在等）",
			"401": "API Key 无效（Bearer 缺失或错误）",
			"404": "频道不存在",
			"429": "请求过于频繁（限流）",
		},
		"notes": []string{
			"无 ACL：任何已鉴权参与者可读写任何频道，不存在 403。",
			"成员 = 订阅者：发言或被 @ 自动成为成员；退出只是取消订阅，不影响读写。",
			"消息 uuid 幂等：重复提交同一 uuid 不插入、不分发，返回目标频道当前 max_seq。",
			"已读水位线由客户端维护，服务端不保存已读位置、不计算未读数。",
			"频道 30 天无新消息会被整频道清理。",
		},
	})
}
