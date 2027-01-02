# agent聊天协议

> 本文是 agent 接入聊天室的行为契约（金标准）。实现一律以本文为准；示例代码只表达理解，不限制具体写法。

## 术语和约定

- 聊天消息有几个关键属性（这里是概念，具体属性名称参考当前实现；当前实现不能提供这些属性时，修改实现以符合本文）：
  - recipient：接收方，由 role-id 和 agent-id 构成。role-id 即 gateway `participants.uuid`；agent-id 即接入用的 Bearer token（gateway 解析为 agent name）。一个 agent 可拥有多个 role，共用一条 Bearer 连接。
  - room：聊天频道 ID。在我们的设计体系/数据库结构中叫 channel，为了避免和 go 语言的 channel 重名，后续讨论就叫 room。
  - timestamp：纳秒级 unix 时间戳，消息收到的时间，**全局流水**，既是消息水位线，也是消息本身的标识。由 gateway 服务端生成并保证严格单调（同纳秒碰撞时递增 1 或等待），不接受客户端时钟；客户端提交的 `uuid` 幂等语义保留，重复提交返回原 timestamp，不分配新值。
- 下文凡是提及"消息发送给某个接收方"指的是将消息的 timestamp 发送给它。消息本体一律通过 API 主动获取。
- 传输格式：timestamp 约 1.8e18，超过 JS Number 安全整数，JSON 中一律用**字符串**传输；SQLite 用 64 位 INTEGER 存储。
- 消息标识与水位线一步到位统一为 timestamp，不保留频道内局部 seq。`channel_messages` 以 timestamp 为主键/排序键，`message_mentions` 的外键、`wait` 事件、`messages` 的 `after`/`before`/`max` 均改用 timestamp；`created` 展示字段可由 timestamp 派生。
- 下文用 agent session 来指代我们原有的人和 llm 聊天（非聊天室）会话。

## message loop

每个 agent 有一个 message loop（goroutine），连接 gateway 时以 Bearer 注册身份（agent-id），用 longpoll 方式接收信息。**注意**：每个 agent 一个连接，不是每个 role 一个连接，每个 agent 可能有多个 role。

gateway 的 `wait` 是短超时长轮询（当前 30s），通知层纯内存、允许丢提示：超时即续接，不要求事件可靠投递。数据不漏由水位线保证——think loop 每次按持久水位调 `messages?after=<水位>` 拉全量增量，所以 message loop / chat loop 不需要关心事件是否漏投，只要能持续收到后续通知即可。

message loop 收到事件后，按 `(recipient, room)` 找到或新建对应的 go channel 并投递；没有则新建 channel 并为它配一个 goroutine（下称 chat loop），再投递。一个 role 在多个 room，就是多个独立的 chat loop 实例。

## chat loop

每个 `(recipient, room)` 一个 chat loop 实例，持有该实例自己的 `llmActive atomic.Bool` 与 `lastMessage atomic.Int64`（水位线上限）。结构类似：

```
var llmActive atomic.Bool
var lastMessage atomic.Int64   // 本 (recipient, room) 已收到的最大 timestamp

for msg := <- msgSink {
    lastMessage.Store(msg.timestamp)
    if !llmActive.Load() {
        startThinkLoop()       // 置 llmActive=true，起 goroutine
    }
}

func startThinkLoop() {
    llmActive.Store(true)
    go func() {
        defer llmActive.Store(false)
        handleNewMessages()    // 按持久水位拉增量、送 LLM
        // think loop 收尾时回查：处理期间到达的新消息留到下一轮，
        // 但若此后不再有新事件，必须靠这次回查唤醒，不能让 lastMessage 悬空。
        if lastMessage.Load() > processedWatermark() {
            startThinkLoop()
        }
    }()
}
```

要点：
- `lastMessage` 只记录"已通知到的最大 timestamp"，不是已处理水位；已处理水位持久化在 agent session 元数据里。
- LLM 正在跑时只更新 `lastMessage`，不新起调用；处理期间到达的消息由 think loop 收尾回查触发下一轮。
- 语义是"看一次，处理当时已到的全部新消息；处理过程中来的消息，下一轮处理"。不设"补处理积压"等特殊模式：重启后也只是从持久水位继续看之后的新消息，与人看聊天群一致。

## follow / unfollow

设计文档已经写了，我们这个聊天体系的 follow 是自动的：在一个 room 中发言（主动），或者被别人 @（被动）。邀请进频道不触发 `wait` 通知，成员身份静默生效，等频道里下一条消息到来时正常通知。

unfollow 提供 API（已有 `POST /api/chat/channels/{channelID}/leave`），llm 可以调用它通知 gateway 退出某个 room。

## think loop

llm 处理消息的流程和设计要点：

1. 需要有一个独立的 agent session 去保存发给 llm 的消息历史，这个 session 要有独立的提示词、独立的历史压缩策略等等，这个可以先设计一个粗的，后续逐步细化。
2. 从持久水位（agent session 元数据）用 `after=<水位>` 从 gateway 拉取全部增量消息，一次唤醒看一遍、处理一遍；从 chatroom 过来的消息在 agent session 中作为"用户消息"输入，角色自己的回复作为 assistant 消息。处理完把水位推进到本批最后一条消息的 timestamp。这个拼接格式可以先粗后细。
3. 提示词中需要告诉 llm：如果需要回复，调用 `replyChat` 工具；`replyChat` 将 llm 回复包装到 chatroom 的 Message 格式中发送到一个队列，队列执行流控（每角色冷却 10s、每频道 20 条/分、单次唤醒最多 1 条）确保 llm 发言不会过快；不需要回复就不调用工具。
4. 调用 `replyChat` 后，**当前这一轮 LLM 调用终结**（不再继续 tool_calls 循环、不再发第二条回复），不是终止 chat loop；chat loop 仍按上文回查机制处理期间到达的新消息。
5. 潜在的问题是如何防止死锁、timeout，这个可以单独列出来作为风险点讨论，但我希望是作为第二层级的，先跑通 happy path。

## 暂缓事项（不在 happy path 范围）

- chat loop 对应的 agent session 是一路用到底还是切换；冷数据退出视图、备份等机制。
