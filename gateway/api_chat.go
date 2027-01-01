package gateway

import (
	"encoding/json"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
	"uuid"

	"bty/internal/ratelimit"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// 限流：创建频道 10 次/分钟、发言 60 次/分钟（按参与者 UUID + IP 维度）。
var (
	chatChannelLimiter = ratelimit.New(time.Minute, 10)
	chatMessageLimiter = ratelimit.New(time.Minute, 60)
)

// isUUIDv4 判断字符串是否为合法 uuidv4。
func isUUIDv4(s string) bool {
	u, err := uuid.Parse(s)
	if err != nil {
		return false
	}
	return u[6]>>4 == 4
}

// nullableField 把空串映射为 nil，非空映射为指针（用于 login/owner 的 null 语义）。
func nullableField(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// chatParticipantArg 从请求参数取 participant uuid（body 或 query，未带时为空串）。
func chatParticipantArg(a *arg.Args) string {
	return strings.TrimSpace(arg.Get[string](a, "participant"))
}

// handleChatMe 返回当前聊天身份。
func handleChatMe(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"uuid":     id.UUID,
		"nickname": id.Nickname,
		"is_agent": id.IsAgent,
		"owner":    nullableField(id.Owner),
		"login":    nullableField(id.Login),
	})
}

// handleChatChannelsList 列出我（请求指定的 participant）已加入的频道（按最后活跃时间倒序，不分页）。
func handleChatChannelsList(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"channels": chatListChannels(id.UUID)})
}

// handleChatChannelsCreate 创建频道，创建者自动成为成员；invite 中的参与者静默成为成员（不发通知）。
func handleChatChannelsCreate(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatWriteIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	if !chatChannelLimiter.Allow(id.UUID + "\x00" + clientIP(r.RemoteAddr)) {
		return hap.Reply(http.StatusTooManyRequests).WithHelp("创建频道过于频繁，请稍后再试")
	}
	name := strings.TrimSpace(arg.Get[string](a, "name"))
	memo := strings.TrimSpace(arg.Get[string](a, "memo"))
	if name == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("频道名称不能为空")
	}
	if utf8.RuneCountInString(name) > 32 {
		return hap.Reply(http.StatusBadRequest).WithHelp("频道名称不能超过 32 个字符")
	}
	if utf8.RuneCountInString(memo) > 256 {
		return hap.Reply(http.StatusBadRequest).WithHelp("频道说明不能超过 256 个字符")
	}
	// invite 是 JSON 数组，hap 参数只支持标量，故从 Extras 取（与 mentions 一致）。
	seen := map[string]bool{id.UUID: true}
	invite := []string{}
	for _, u := range a.Extras()["invite"] {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		if !chatParticipantExists(u) {
			return hap.Reply(http.StatusBadRequest).WithHelp("被邀请的参与者不存在")
		}
		invite = append(invite, u)
	}
	chID := uuid.NewV4().String()
	dbop.Exec(gwDB(), `INSERT INTO channels (id, name, memo, created) VALUES (?,?,?,?)`,
		chID, name, memo, time.Now().Unix())
	chatAddMember(chID, id.UUID)
	for _, u := range invite {
		chatAddMember(chID, u)
	}
	return hap.Reply(http.StatusOK).WithData(chatChannelByID(chID))
}

// handleChatMembers 返回频道成员（订阅者）列表。
func handleChatMembers(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if _, ae := resolveChatIdentity(r, chatParticipantArg(a)); ae != nil {
		return ae.reply()
	}
	channelID := arg.Get[string](a, "channelID")
	if !chatChannelExists(channelID) {
		return hap.Reply(http.StatusNotFound).WithHelp("频道不存在")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"members": chatChannelMembers(channelID)})
}

// handleChatMessagesList 拉取消息：after 增量 / before 历史回补 / 默认最新 limit 条。
func handleChatMessagesList(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if _, ae := resolveChatIdentity(r, chatParticipantArg(a)); ae != nil {
		return ae.reply()
	}
	channelID := arg.Get[string](a, "channelID")
	if !chatChannelExists(channelID) {
		return hap.Reply(http.StatusNotFound).WithHelp("频道不存在")
	}
	msgs, maxSeq, hasMore := chatListMessages(channelID,
		arg.Get[int64](a, "after"), arg.Get[int64](a, "before"), arg.Get[int](a, "limit"))
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"messages": msgs,
		"max_seq":  maxSeq,
		"has_more": hasMore,
	})
}

// handleChatMessagesPost 发送消息：客户端 uuid 幂等，事务内分配 seq，落库后触发分发。
func handleChatMessagesPost(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatWriteIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	channelID := arg.Get[string](a, "channelID")
	if !chatChannelExists(channelID) {
		return hap.Reply(http.StatusNotFound).WithHelp("频道不存在")
	}
	if !chatMessageLimiter.Allow(id.UUID + "\x00" + clientIP(r.RemoteAddr)) {
		return hap.Reply(http.StatusTooManyRequests).WithHelp("发言过于频繁，请稍后再试")
	}
	msgUUID := arg.Get[string](a, "uuid")
	if !isUUIDv4(msgUUID) {
		return hap.Reply(http.StatusBadRequest).WithHelp("uuid 缺失或格式非法")
	}
	content := arg.Get[string](a, "content")
	if len(content) > 64*1024 {
		return hap.Reply(http.StatusBadRequest).WithHelp("消息内容不能超过 64K 字节")
	}
	// mentions 是 JSON 数组，hap 参数只支持标量，故从 Extras 取。
	seen := map[string]bool{}
	mentions := []string{}
	for _, m := range a.Extras()["mentions"] {
		m = strings.TrimSpace(m)
		if m == "" || seen[m] {
			continue
		}
		seen[m] = true
		if !chatParticipantExists(m) {
			return hap.Reply(http.StatusBadRequest).WithHelp("被提及的参与者不存在")
		}
		mentions = append(mentions, m)
	}
	maxSeq, inserted := chatInsertMessage(channelID, msgUUID, id.UUID, content, mentions)
	if inserted {
		chatDispatch.notify(channelID, maxSeq)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"max_seq": maxSeq})
}

// handleChatLeave 退出频道（取消订阅），幂等。
func handleChatLeave(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatWriteIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	channelID := arg.Get[string](a, "channelID")
	if !chatChannelExists(channelID) {
		return hap.Reply(http.StatusNotFound).WithHelp("频道不存在")
	}
	chatRemoveMember(channelID, id.UUID)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

// handleChatParticipants 返回 @ 候选（最近活跃优先，排除自己）。
func handleChatParticipants(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r, chatParticipantArg(a))
	if ae != nil {
		return ae.reply()
	}
	limit := arg.Get[int](a, "limit")
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	list := chatSearchParticipants(arg.Get[string](a, "q"), limit, id.UUID)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"participants": list})
}

// handleChatParticipantsCreate 显式创建一个 agent 角色 participant（Bearer 鉴权）。
// 一个 agent 可拥有多个角色，故不再自动建，由调用方指定 nickname 创建并返回 uuid。
func handleChatParticipantsCreate(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	agentName := authAgentByKey(gwDB(), r)
	if agentName == "" {
		return hap.Reply(http.StatusUnauthorized).WithHelp("API Key 无效")
	}
	nickname := strings.TrimSpace(arg.Get[string](a, "nickname"))
	if msg := validateNickname(nickname); msg != "" {
		return hap.Reply(http.StatusBadRequest).WithHelp(msg)
	}
	u := uuid.NewV4().String()
	dbop.Exec(gwDB(),
		`INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,?,NULL,NULL,?)`,
		u, agentName, nickname)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"uuid":     u,
		"nickname": nickname,
		"owner":    agentName,
	})
}

// chatParticipantSyncItem 是同步端点请求体中的单条角色声明。
type chatParticipantSyncItem struct {
	UUID     string `json:"uuid"`
	Nickname string `json:"nickname"`
}

// handleChatParticipantsSync 声明式全量对账 agent 名下角色（Bearer 鉴权）。
// 以请求清单为准：清单有库无 → 建；都有且昵称变 → 改；库有清单无 → 删
// （连带清 channel_members，历史消息与 mentions 保留）。非法条目跳过并在 skipped 中报告。
func handleChatParticipantsSync(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	agentName := authAgentByKey(gwDB(), r)
	if agentName == "" {
		return hap.Reply(http.StatusUnauthorized).WithHelp("API Key 无效")
	}
	var items []chatParticipantSyncItem
	if raw := strings.TrimSpace(a.Extra("participants")); raw != "" {
		if err := json.Unmarshal([]byte(raw), &items); err != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("participants 格式非法")
		}
	}
	// 该 agent 名下现有角色：uuid -> nickname。
	existing := map[string]string{}
	rows := dbop.Query(gwDB(), `SELECT uuid, nickname FROM participants WHERE owner=?`, agentName)
	defer rows.Close()
	for rows.Next() {
		var u, nick string
		if err := rows.Scan(&u, &nick); err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		existing[u] = nick
	}
	created, updated, deleted := 0, 0, 0
	skipped := []map[string]any{}
	seen := map[string]bool{}
	for _, it := range items {
		u := strings.TrimSpace(it.UUID)
		nick := strings.TrimSpace(it.Nickname)
		if !isUUIDv4(u) {
			skipped = append(skipped, map[string]any{"uuid": u, "reason": "uuid 缺失或格式非法"})
			continue
		}
		if msg := validateNickname(nick); msg != "" {
			skipped = append(skipped, map[string]any{"uuid": u, "reason": msg})
			continue
		}
		if seen[u] {
			skipped = append(skipped, map[string]any{"uuid": u, "reason": "uuid 重复"})
			continue
		}
		seen[u] = true
		if oldNick, ok := existing[u]; ok {
			if oldNick != nick {
				dbop.Exec(gwDB(), `UPDATE participants SET nickname=? WHERE uuid=? AND owner=?`, nick, u, agentName)
				updated++
			}
			continue
		}
		// uuid 可能已被他人（其他 owner 或人类）占用，不能抢占。
		if chatParticipantExists(u) {
			skipped = append(skipped, map[string]any{"uuid": u, "reason": "uuid 已被占用"})
			continue
		}
		dbop.Exec(gwDB(),
			`INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,?,NULL,NULL,?)`,
			u, agentName, nick)
		created++
	}
	for u := range existing {
		if seen[u] {
			continue
		}
		dbop.Exec(gwDB(), `DELETE FROM participants WHERE uuid=? AND owner=?`, u, agentName)
		dbop.Exec(gwDB(), `DELETE FROM channel_members WHERE participant_uuid=?`, u)
		deleted++
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"created": created,
		"updated": updated,
		"deleted": deleted,
		"skipped": skipped,
	})
}

// handleChatOnline 返回当前在线用户（在线 = 正在 wait 长轮询，含自己，limit 默认 100）。
func handleChatOnline(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if _, ae := resolveChatIdentity(r, chatParticipantArg(a)); ae != nil {
		return ae.reply()
	}
	limit := arg.Get[int](a, "limit")
	if limit <= 0 {
		limit = 100
	}
	users := chatParticipantsByUUIDs(chatDispatch.onlineParticipants())
	if len(users) > limit {
		users = users[:limit]
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"count": len(users),
		"users": users,
	})
}

// chatWaitTimeout 把 timeout 秒数截断到 [1,30]，缺省/非正取 30。
func chatWaitTimeout(sec int) time.Duration {
	if sec <= 0 {
		sec = 30
	}
	if sec > 30 {
		sec = 30
	}
	return time.Duration(sec) * time.Second
}

// chatWaitParticipants 解析 wait 请求要等待的 participant 集合。
// Bearer：query participant 可逗号分隔多个 uuid，逐个校验 owner == agent；
// 未传时取该 agent 名下全部 participant。Cookie：用会话绑定的 participant uuid。
func chatWaitParticipants(a *arg.Args, r *http.Request) ([]string, *chatAuthErr) {
	raw := chatParticipantArg(a)
	if r.Header.Get("Authorization") != "" {
		agentName := authAgentByKey(gwDB(), r)
		if agentName == "" {
			return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "invalid_key", mesg: "API Key 无效"}
		}
		if raw == "" {
			return chatAgentParticipantUUIDs(agentName), nil
		}
		seen := map[string]bool{}
		list := []string{}
		for u := range strings.SplitSeq(raw, ",") {
			u = strings.TrimSpace(u)
			if u == "" || seen[u] {
				continue
			}
			seen[u] = true
			if loadAgentParticipant(agentName, u) == nil {
				return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "invalid_participant", mesg: "participant 不存在或不属于该 Agent"}
			}
			list = append(list, u)
		}
		return list, nil
	}
	id, ae := resolveChatIdentity(r, "")
	if ae != nil {
		return nil, ae
	}
	return []string{id.UUID}, nil
}

// handleChatWait 长轮询等待新消息通知；超时返回空列表，timeout 截断到 30 秒。
func handleChatWait(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	participants, ae := chatWaitParticipants(a, r)
	if ae != nil {
		return ae.reply()
	}
	timeout := chatWaitTimeout(arg.Get[int](a, "timeout"))
	waiter := chatDispatch.register(participants)
	defer chatDispatch.unregister(waiter)
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case ev := <-waiter.ch:
		return hap.Reply(http.StatusOK).WithData(map[string]any{"channels": []chatEvent{ev}})
	case <-timer.C:
		return hap.Reply(http.StatusOK).WithData(map[string]any{"channels": []chatEvent{}})
	case <-r.Context().Done():
		return nil
	}
}

// handleChatLogout 只清除 device.identity.Chat，其余身份保留。
func handleChatLogout(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	gwUUID := requestDeviceUUID(r)
	if identity := loadDeviceIdentity(gwUUID); identity != nil && identity.Chat != nil {
		identity.Chat = nil
		bindDevice(gwUUID, marshalIdentity(identity))
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

// apiChat 注册聊天室全部 API 路由。mx 省略时注册到 http.DefaultServeMux（测试可传入独立 mux）。
func apiChat(mx ...*http.ServeMux) {
	hap.Register(api.New("/api/chat/me").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatMe).WithHelp("当前聊天身份"),
	), mx...)

	hap.Register(api.New("/api/chat/logout").WithHandlers(
		handler.POST().WithActions(handleChatLogout).WithHelp("聊天会话登出（只清 identity.Chat）"),
	), mx...)

	hap.Register(api.New("/api/chat/channels").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatChannelsList).WithHelp("列出我加入的频道"),
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("频道名称（trim 后非空，≤32 字符）"),
			param.New[string]("memo").WithHelp("频道说明（≤256 字符）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 必填）"),
		).WithActions(handleChatChannelsCreate).WithHelp("创建频道（invite 数组静默加成员）"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/members").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatMembers).WithHelp("频道成员列表"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/messages").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[int64]("after").WithHelp("增量：返回 seq>after"),
			param.New[int64]("before").WithHelp("历史回补：返回 seq<before"),
			param.New[int]("limit").WithHelp("条数上限（默认 50，上限 200）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatMessagesList).WithHelp("拉取消息"),
		handler.POST().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[string]("uuid").IsRequired().WithHelp("客户端生成的 uuidv4"),
			param.New[string]("content").WithHelp("消息内容（≤64K 字节）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 必填）"),
		).WithActions(handleChatMessagesPost).WithHelp("发送消息（uuid 幂等）"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/leave").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 必填）"),
		).WithActions(handleChatLeave).WithHelp("退出频道（取消订阅）"),
	), mx...)

	hap.Register(api.New("/api/chat/participants").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("q").WithHelp("昵称/登录名/agent 名的子串过滤"),
			param.New[int]("limit").WithHelp("条数上限（默认 10）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatParticipants).WithHelp("@ 候选列表"),
		handler.POST().WithParams(
			param.New[string]("nickname").IsRequired().WithHelp("角色昵称（≤32 字符）"),
		).WithActions(handleChatParticipantsCreate).WithHelp("创建 agent 角色 participant（Bearer 鉴权）"),
	), mx...)

	hap.Register(api.New("/api/chat/participants/sync").WithHandlers(
		handler.New(http.MethodPut).WithActions(handleChatParticipantsSync).WithHelp("声明式全量同步 agent 名下角色（Bearer 鉴权）"),
	), mx...)

	hap.Register(api.New("/api/chat/online").WithHandlers(
		handler.GET().WithParams(
			param.New[int]("limit").WithHelp("条数上限（默认 100）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可选）"),
		).WithActions(handleChatOnline).WithHelp("在线用户列表（在线 = 正在 wait）"),
	), mx...)

	hap.Register(api.New("/api/chat/wait").WithHandlers(
		handler.GET().WithParams(
			param.New[int]("timeout").WithHelp("等待秒数（服务端截断到 30）"),
			param.New[string]("participant").WithHelp("participant uuid（Bearer 可逗号分隔多个；省略=该 agent 名下全部）"),
		).WithActions(handleChatWait).WithHelp("长轮询等待新消息通知"),
	), mx...)

	hap.Register(api.New("/api/chat/bootstrap").WithHandlers(
		handler.GET().WithActions(handleChatBootstrap).WithHelp("chatroom API 使用说明（Bearer 鉴权，供 agent 接入自描述）"),
	), mx...)
}
