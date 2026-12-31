package gateway

import (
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

// handleChatMe 返回当前聊天身份。
func handleChatMe(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r)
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

// handleChatChannelsList 列出全部频道（按最后活跃时间倒序，不分页）。
func handleChatChannelsList(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if _, ae := resolveChatIdentity(r); ae != nil {
		return ae.reply()
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"channels": chatListChannels()})
}

// handleChatChannelsCreate 创建频道，创建者自动成为成员。
func handleChatChannelsCreate(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r)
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
	chID := uuid.NewV4().String()
	dbop.Exec(gwDB(), `INSERT INTO channels (id, name, memo, created) VALUES (?,?,?,?)`,
		chID, name, memo, time.Now().Unix())
	chatAddMember(chID, id.UUID)
	return hap.Reply(http.StatusOK).WithData(chatChannelByID(chID))
}

// handleChatMembers 返回频道成员（订阅者）列表。
func handleChatMembers(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if _, ae := resolveChatIdentity(r); ae != nil {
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
	if _, ae := resolveChatIdentity(r); ae != nil {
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
	id, ae := resolveChatIdentity(r)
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
	id, ae := resolveChatIdentity(r)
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
	id, ae := resolveChatIdentity(r)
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

// handleChatWait 长轮询等待新消息通知；超时返回空列表，timeout 截断到 30 秒。
func handleChatWait(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	id, ae := resolveChatIdentity(r)
	if ae != nil {
		return ae.reply()
	}
	timeout := chatWaitTimeout(arg.Get[int](a, "timeout"))
	waiter := chatDispatch.register(id.UUID)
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
		handler.GET().WithActions(handleChatMe).WithHelp("当前聊天身份"),
	), mx...)

	hap.Register(api.New("/api/chat/logout").WithHandlers(
		handler.POST().WithActions(handleChatLogout).WithHelp("聊天会话登出（只清 identity.Chat）"),
	), mx...)

	hap.Register(api.New("/api/chat/channels").WithHandlers(
		handler.GET().WithActions(handleChatChannelsList).WithHelp("列出全部频道"),
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("频道名称（trim 后非空，≤32 字符）"),
			param.New[string]("memo").WithHelp("频道说明（≤256 字符）"),
		).WithActions(handleChatChannelsCreate).WithHelp("创建频道"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/members").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
		).WithActions(handleChatMembers).WithHelp("频道成员列表"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/messages").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[int64]("after").WithHelp("增量：返回 seq>after"),
			param.New[int64]("before").WithHelp("历史回补：返回 seq<before"),
			param.New[int]("limit").WithHelp("条数上限（默认 50，上限 200）"),
		).WithActions(handleChatMessagesList).WithHelp("拉取消息"),
		handler.POST().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
			param.New[string]("uuid").IsRequired().WithHelp("客户端生成的 uuidv4"),
			param.New[string]("content").WithHelp("消息内容（≤64K 字节）"),
		).WithActions(handleChatMessagesPost).WithHelp("发送消息（uuid 幂等）"),
	), mx...)

	hap.Register(api.New("/api/chat/channels/{channelID}/leave").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("channelID").IsRequired().WithHelp("频道 ID"),
		).WithActions(handleChatLeave).WithHelp("退出频道（取消订阅）"),
	), mx...)

	hap.Register(api.New("/api/chat/participants").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("q").WithHelp("昵称/登录名/agent 名的子串过滤"),
			param.New[int]("limit").WithHelp("条数上限（默认 10）"),
		).WithActions(handleChatParticipants).WithHelp("@ 候选列表"),
	), mx...)

	hap.Register(api.New("/api/chat/wait").WithHandlers(
		handler.GET().WithParams(
			param.New[int]("timeout").WithHelp("等待秒数（服务端截断到 30）"),
		).WithActions(handleChatWait).WithHelp("长轮询等待新消息通知"),
	), mx...)

	hap.Register(api.New("/api/chat/bootstrap").WithHandlers(
		handler.GET().WithActions(handleChatBootstrap).WithHelp("chatroom API 使用说明（Bearer 鉴权，供 agent 接入自描述）"),
	), mx...)
}
