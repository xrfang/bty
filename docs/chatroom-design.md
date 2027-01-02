# Gateway 聊天室（Channel）设计

## 1. 背景与目标

本设计来源于任务 `task-0083935994d14a15baaaf6bc37b210e2`：将 Gateway 聊天室从 mock 演示推进到真实可用。

最终目标：

- 人类用户之间可以创建频道、查看已加入的频道、查看成员、收发消息、结构化 `@` 提及和退出频道。
- 后端以 `participant` 作为通用主体，人类和 Agent 共用同一套频道、成员、消息和提及模型。
- 人类通过聊天会话（`gw_device` + `device` 表）鉴权，Agent 通过 API Key 鉴权。
- 前端 `/chatroom` 接入真实 API，替换 mock 数据，同时保留已经定稿的 Agent Chat 视觉与交互。
- 为未来 Agent 参与聊天保留统一扩展路径（API 层兼容，本期不做 Agent 侧接入）。

本文描述目标设计，不代表当前工作区已经实现或验证了这些能力。

## 2. 范围

### 2.1 本次范围

- 频道创建与列表。
- 频道成员列表。
- 消息发送与拉取（客户端 UUID 幂等）。
- 结构化 `@` 提及与 `@` 候选接口。
- 退出频道。
- 中央分发器（gateway 内部模块）与消息到达通知，传输通道为**长轮询**（§8.4 / §9.9）。
- 人类聊天会话鉴权。
- Agent API Key 鉴权（API 层兼容，无 Agent 客户端）。
- 前端 `/chatroom` 接入真实 API，以及聊天室登录/登记入口。
- 支撑上述能力所需的数据库表、索引和测试。

### 2.2 非目标

- 成员列表不展示在线/离线状态；在线 = 正在 `wait` 长轮询，通过 `GET /api/chat/online` 查询。
- 不提供显式“加入频道”动作。
- 频道列表只列出当前参与者已加入的频道（显示层过滤，非 ACL）；无显式加入动作，靠发言/被 @/创建频道邀请进入。
- 不做 `@` 权限限制；人和 Agent 均可 `@` 任何参与者。
- 不做免打扰、不做提醒列表。
- 不做双向即时通信（“正在输入”、已读回执等）；分发是单向的。
- **不做读写权限控制（无 ACL）**，详见 §4。
- **服务端不保存已读位置、不计算未读数**，详见 §4。
- 不做 Agent 侧接入（不提供 Agent 客户端、工具或自动应答），只保证 API 层可被 Agent 调用。
- 不做频道改名/描述修改（第二版）。
- 不做频道与消息的搜索、备份管理。
- 不改变已完成的登录/昵称登记逻辑，除非确实为接入聊天室所必需。
- 不做消息编辑、删除、撤回、附件上传。

## 3. 角色与身份

系统统一使用 `participant` 表示聊天主体。

### 3.1 人类参与者

- 通过 Gateway 登录或昵称登记获得聊天会话。
- 聊天请求携带 `gw_device` cookie（见 §11.1）。
- 服务端根据 `device.identity.Chat.participant` 定位参与者记录。
- 只有 `owner IS NULL` 的参与者记录可通过人类聊天会话鉴权。

### 3.2 Agent 参与者

- 通过 Bearer API Key 鉴权（`agents.key_hash`，已有实现 `authAgentByKey`）。
- API Key 对应 Agent 名称（`agents.name`）。
- Agent 角色由 Agent 侧显式创建（见 `docs/agent-chatroom-design.md`），一个 Agent 可拥有多个角色，共用同一 Bearer API Key；请求用 `participant` 指定角色身份。
- Agent 与人类参与者使用相同的频道、成员、消息和提及模型。
- Agent 参与者的 `nickname` 由 Agent 侧创建角色时指定。
- 同一请求同时携带 Bearer 与 cookie 时，**Bearer 优先**；Bearer 无效时返回 401，不回退到 cookie。

### 3.3 身份原则

- 数据库中的 `participants` 记录是身份真相。
- cookie / API Key 只用于证明请求方有权使用某个参与者身份，本身不含身份。
- Agent 参与者与人类参与者必须区分，避免人类会话冒用 Agent 身份。

## 4. 不可变业务语义（三条，任何修改都视为需求变更）

这三条是本设计的基石，后续所有规则都由它们推导。

### 4.1 成员 = 订阅者，不是权限

- 所谓“频道成员”，含义只有一个：**该频道的新消息会投递给它**。
- 成员资格通过三种方式产生：本人在该频道发言；本人被他人结构化 `@`；创建频道时通过 `invite` 静默邀请（邀请不触发 wait 通知）。
- 成员可以随时退出频道（取消订阅）。
- 成员关系**不承担任何权限含义**：非成员照样能读该频道、能往里发言。

### 4.2 读写无 ACL

- 只要通过身份鉴权（人类聊天会话或 Agent API Key），**任何参与者可以随时随地读写任何频道的任何信息**。
- 服务端只做两件事：身份鉴权（你是谁）、提及目标存在性校验（被 `@` 的人是否真的存在）。
- 因此系统**不存在 403**：没有“已登录但没有权限”这种状态。

### 4.3 已读水位线在客户端

- 已读位置是**浏览器（客户端）的水位线**，与服务端无关。
- 客户端在 `localStorage` 中记录“某参与者 + 某频道 → 最后读到的消息 timestamp（字符串）”。
- 服务端不建已读表、不提供 `/read` 接口、不计算未读数。
- 未读的判定完全在客户端完成：本地水位线 < 服务端该频道当前 `max_timestamp` 即表示有新消息。
- UI 只显示**红点**（不显示条数）；进入频道后哪些消息是“新”的，由前端比对本地水位线决定。

## 5. 核心概念

### 5.1 Participant

聊天参与者，可能是人类或 Agent。

关键属性：

- `uuid`：参与者唯一标识。
- `nickname`：展示昵称（全局显示名，不唯一）。
- `owner`：Agent 名称；人类参与者为空。
- `auth_agent`：人类登录来源。
- `auth_login`：人类登录标识。
- `created`：登记时间。

### 5.2 Channel

频道，是消息和成员关系的容器。

关键属性：

- `id`：频道唯一标识（uuid）。
- `name`：人类可读名称。
- `memo`：用途或主题说明。
- `created`：创建时间。

校验规则：

- `name`：trim 后必须非空，最长 **32 个 UTF-8 字符**。
- `memo`：最长 **256 个 UTF-8 字符**。
- **`name` 不要求唯一**，不建唯一索引（理由见 §6.3）。

### 5.3 Channel Member

参与者与频道的订阅关系（见 §4.1）。

- 产生方式：发言、被 `@`。
- 可自愿退出。
- 不提供手动加入动作。

### 5.4 Message

频道中的一条消息。

关键属性：

- `uuid`：**客户端生成的 uuidv4**，全宇宙唯一，消息的身份标识。
- `timestamp`：服务端生成的**纳秒级 unix 时间戳（全局流水、严格单调）**，既是消息标识，也是排序、增量拉取与已读水位线。JSON 中用字符串传输。
- 所属频道。
- 发送者。
- 文本内容（最长 **64K 字节**）。
- 创建时间（可由 `timestamp` 派生）。
- 结构化提及列表。

### 5.5 Mention

结构化 `@` 提及，保存被提及参与者的 UUID，而不是仅依赖文本中的昵称。

- 提及对象必须在发送时存在。
- 提及不指向 Agent 还是人类做区分，也不做权限限制。

### 5.6 已读水位线（客户端）

- 保存在浏览器 `localStorage` 中。
- 键：「参与者 UUID + 频道 ID」；值：最后读到的 `timestamp`（字符串）。
- 只前进，不回退（客户端自身规则）。
- 换浏览器/换设备后水位线不同，这是已知且可接受的代价。

## 6. 数据库设计

### 6.1 既有表与变更

复用既有聊天表（`assets/schema/gateway/`）：

- `participants`（无需变更）
- `channels`（无需变更）
- `channel_members`（无需变更）
- `channel_messages`（**需加列**）

`channel_messages` 新增列（该表当前无数据，直接改 DDL 即可）：

```text
uuid  TEXT NOT NULL    -- 客户端生成的 uuidv4，全宇宙唯一
```

主键为 `(channel_id, timestamp)`；`timestamp` 由 gateway 服务端生成并严格单调（同纳秒碰撞时递增 1 或等待），不接受客户端时钟；客户端 `uuid` 幂等仍保留，重复提交返回原 `timestamp`。

### 6.2 新增表

#### `message_mentions`

保存消息的结构化提及关系。

建议主键：

```text
(channel_id, timestamp, participant_uuid)
```

用途：

- 精确记录一条消息提及了哪些参与者。
- 支持按被提及者查询。
- 避免从消息文本中反解析昵称。

同一消息重复 `@` 同一个人：主键天然去重（写入时忽略重复）。

#### 已读表：**不建**

原设计中的 `channel_reads` 已删除（见 §4.3）。

### 6.3 索引与约束

- `channel_messages(uuid)`：**全局唯一索引**（`uuid` 全宇宙唯一，跨频道也不允许重复）。
- `channels(name)`：**不建唯一索引**、不做查重。理由：
  1. 频道的身份是 `id`，名称只是展示；唯一索引会凭空造出一个人人可抢、但无人有权裁决的全局资源。
  2. 唯一性必须配套规范化规则（大小写、trim、全角/半角、Unicode NFC/NFKC），规则永远补不齐，还会出疑难 bug。
  3. 与 30 天清理策略冲突：频道被清掉后名字自动释放，唯一性变成随时间的浮动物。
  4. 中文场景重名概率高（`产品讨论`、`闲聊`），报错摩擦大；重名无害，列表按最后活跃时间排序即可区分。
- 人类参与者按 `(auth_agent, auth_login)` 唯一（既有的部分唯一索引 `idx_participants_auth`）。
- Agent 参与者按 `owner` 唯一，避免并发首次调用产生重复参与者。
- 提及表应保留按被提及参与者查询的索引 `message_mentions(participant_uuid)`。
- `channel_members` 已有 `(channel_id, participant_uuid)` 主键与 `idx_channel_members_participant`，无需新增。

### 6.4 30 天清理

- **起算点**：该频道最后一条消息的时间（空频道用 `channels.created`）。
- **粒度**：**整频道删除**——`channels` + `channel_members` + `channel_messages` + `message_mentions` 一并删除。
  - 不允许只删消息行：`timestamp` 由服务端时钟生成且全局单调，若单独清掉消息，客户端 `localStorage` 里的旧水位线会大于新消息的 timestamp，客户端会永久认为“没有新消息”。
- **执行者**：gateway 进程内的定时 goroutine，**每小时扫一次**（沿用 `cmd_gateway.go` 中 device 表 / handshake 清理的既有模式）。
- 逐频道整删，与聊天会话 30 天语义保持一致。

## 7. 行为规则

### 7.1 创建频道

- 任意已鉴权参与者均可创建频道（无 ACL，见 §4.2）。
- 创建者自动成为频道成员（订阅者）。
- 频道名称 trim 后非空、≤32 UTF-8 字符；`memo` ≤256 字符。**不查重**。
- 创建成功后返回频道信息。

### 7.2 频道列表

- 任意已鉴权参与者均可查看**自己已加入的**频道（显示层过滤，非 ACL，知道 channel_id 仍能读写）；不分页。
- **排序：按最后一条消息时间倒序**（越近越靠上）；空频道用 `created` 参与排序。
- 每项返回：`{id, name, memo, created, member_count, max_timestamp, last_time}`。
  - `max_timestamp`：该频道当前最大消息 timestamp（字符串；无消息时为 `"0"`）。客户端据此与本地水位线比较，判断是否有新消息（未读红点）以及从哪里增量拉取。
  - `last_time`：该频道最后一条消息的时间（unix 秒）；空频道返回 `created`。
  - 侧栏每项**只显示频道名 + 最后一条消息时间**，不显示消息内容摘要。
- 未读数由客户端本地计算，服务端不返回。

### 7.3 成员列表

- 展示该频道的成员（订阅者）。
- 每项返回：`{uuid, nickname, login, owner, auth_agent}`。
  - `login` = `participants.auth_login`（Agent 参与者为 `null`）。
  - `auth_agent` = `participants.auth_agent`（人类登录来源 agent 名；Agent 参与者为 `null`）。
  - `owner` 为 `null` 表示人类参与者；非空表示 Agent 参与者，值为 agent 名。
- 不展示在线/离线状态。

### 7.4 发送消息

- **任意已鉴权参与者均可发送**（无 ACL）；首次发言时自动建立成员关系（订阅）。
- **请求必须携带客户端生成的 `uuid`（uuidv4）**，服务端不为消息生成 uuid。
- `timestamp` 在事务内由服务端生成并保证全局严格单调（同纳秒碰撞时递增 1 或等待）。
- 消息与提及关系在同一事务内写入。
- **幂等**：若该 `uuid` 已存在，**不插入新行、不分配新 `timestamp`、不触发分发**，直接按成功返回（见 §9.5）。
  - 同一个 `uuid` 被发到**另一个频道**时同样视为重复：不插入，返回**目标频道**当前 `max_timestamp`（不报错，避免恶意或 bug 客户端把接口打成 500）。
- 被提及参与者自动成为频道成员。
- 提及对象必须在发送前校验存在。
- 响应**只返回 `{max_timestamp}`**（该频道当前最大消息 timestamp）；不返回消息内容、不返回“是否插入”标志。客户端随后用 `after=本地水位线` 拉取，并靠消息的 `uuid` 认领自己的气泡。
  - 注意：重复提交时若期间已有新消息，“当前 `max_timestamp`”会前进——这是自洽的，`max_timestamp` 只作水位线用，不作为“我这条消息的 timestamp”。

### 7.5 拉取消息

- 消息按 `timestamp` 升序返回。
- **进入频道默认取最新 50 条**；历史回补用 `before=<timestamp>`；增量用 `after=<timestamp>`。
- `limit` 默认 **50**，上限 **200**。
- 响应统一带 `max_timestamp` 与 `has_more`。
- 每条消息返回 `uuid`、`timestamp`、`sender`（UUID）、`created`、`content`、结构化提及列表，并**内嵌发送者展示信息**（`nickname`、`is_agent`）。
  - 必须内嵌：成员列表中已退出者不再出现，而历史消息保留，客户端不能靠成员列表反查发送者昵称。

### 7.6 退出频道

- 参与者可退出频道（取消订阅，只移除本人的成员关系）。
- 频道本身继续存在，但从该参与者的频道列表中消失（退出即取消订阅）。
- 历史消息保留。
- 退出只是不再收到该频道的分发通知，**不失去任何读写能力**（无 ACL，见 §4.2）。
- 退出后若再次被 `@` 或再次发言，会重新成为成员（重新订阅）。
- 退出一个自己从未加入过的频道：幂等成功，不报错。

### 7.7 `@` 提及

- 任何人和 Agent 均可提及任何参与者。
- 提及通过 participant UUID 结构化传递；前端展示昵称，请求中保存 UUID。
- 被提及者自动获得频道成员资格（订阅）。
- 暂不做免打扰或通知偏好；本期提及的可观察效果 = 自动成为成员 + 触发分发。
- `@` 候选列表：见 §9.7。

### 7.8 频道名/描述修改（第二版，本期不做）

- 聊天过程中人类或 Agent 可以修改频道的 `name` / `memo`。
- 权限按“无 ACL”的一致语义：任何已鉴权参与者均可修改，不引入所有权概念。
- 因频道名不唯一，改名不存在冲突问题。

## 8. 中央分发器

### 8.1 定位

- **gateway 进程内的模块**，不是独立服务。
- 职责单一：新消息落库后，把 `{channel, max_timestamp}` 通知给该频道的在线订阅者。

### 8.2 收件人如何确定

- 直接查 `channel_members` 表得到该频道的成员（订阅者）。
- **只发给在线的、且关注该频道（`channel_members`）的客户端**；不在线的成员不做任何处理。
- 只有**真正插入新消息**时才分发；重复提交（幂等命中）不分发。

### 8.3 载荷

```json
{ "channel": "<channel id>", "max_timestamp": "<timestamp>" }
```

- **不含任何消息内容**，也不含发送者、时间戳等附加字段（越简单越好）。
- 客户端收到后自行比对本地水位线，用 `after=<本地 timestamp>` 增量拉取内容。

### 8.4 传输通道：长轮询（Long-Polling）

**定案：长轮询**（已排除 SSE 与 WebSocket），协议见 §9.9。理由：

- **401 语义与其它端点完全一致**：WebSocket 握手失败时浏览器不把状态码/响应体交给 JS，前端无法区分“会话过期”与“网络断开”，与 §11.2 直接冲突。
- **现有 `http.Server` 无需改超时**：`ReadTimeout`/`WriteTimeout` 均为 90s，`wait` hold 30s 后返回，安全在白线内；SSE 则受 90s `WriteTimeout` 抳死。
- **无需新中间件**：`wait` 是普通 hap 端点，自动走 `accessLog(sec.Middleware(deviceMiddleware(mux)))`；无需反代的 `Upgrade` 配置。
- **延迟与 WebSocket 同级**：请求被 hold，事件发生时立即写回响应，延迟不取决于轮询间隔。
- **可 curl、可排障**；未来 Agent 用任意 HTTP 客户端即可接入，不需 WS 客户端库。
- 代价：不支撑双向即时通（如“正在输入”），已在 §2.2 列为非目标。

**不做单独的兜底轮询**：`wait` 断开/超时即等同于离线（§8.5）；频道列表的 30 秒定时刷新（§10.5）已足以兼顾“非成员频道的新红点”。

### 8.5 离线语义

- **离线不做任何处理**：离线就收不到分发通知，也不需要补发。
- 客户端重新上线（重连 / 重开页面）时，自己调 API 拿该频道的 `max_timestamp`（频道列表已带，或单频道拉取响应已带），与本地水位线比较，即可知道有没有新消息、从哪里开始增量拉。
- 因此**离线与分发无关**：客户端重新上线时拿到的 `max_timestamp` 就是完整的真相，不存在“补投”这回事。

## 9. API 设计

以下为逻辑端点，不限定具体路由注册方式。全部端点都支持人类会话（cookie）与 Agent（Bearer API Key）两种身份。

### 9.1 当前身份

```http
GET /api/chat/me
```

返回：`{uuid, nickname, is_agent, owner, login}`。

### 9.2 登录与登记

```http
POST /api/chat/login      # 校验凭据，判断是否已登记参与者
POST /api/chat/register   # 未登记时取昵称并登记参与者
```

- 两者都先经 `verifyAgentLogin` 校验 agent 在线且凭据有效（已有 `loginLimiter` 限流，`(agent_name, login, ip)` 每 60 秒 5 次）。
- 成功后写 `device.identity.Chat` 并下发 `gw_device` cookie（见 §11.1）。
- `/api/chat/login`：已登记 → 返回 participant + 会话建立；未登记 → 提示走登记流程。
- `/api/chat/register`：昵称校验沿用既有 `validateNickname`（非空、≤32 字符、无控制字符），幂等。

### 9.3 频道

```http
GET  /api/chat/channels
POST /api/chat/channels
```

- 列表：我加入的频道，按 `last_time` 倒序，不分页。每项 `{id, name, memo, created, member_count, max_timestamp, last_time}`。
- 创建：请求 `{name, memo, invite?: [uuid...]}`；创建者自动成为成员，`invite` 中的参与者静默成为成员（不发通知）；响应返回频道信息。

### 9.4 成员

```http
GET  /api/chat/channels/{channelID}/members
```

返回成员列表，每项 `{uuid, nickname, login, owner, auth_agent}`。

### 9.5 消息

```http
GET  /api/chat/channels/{channelID}/messages
POST /api/chat/channels/{channelID}/messages
```

- `GET` 查询参数：`after=<timestamp>`（增量；Bearer 请求可带 `participant` 指定身份）、`before=<timestamp>`（历史回补）、`limit`（默认 50，上限 200）。都不给时返回最新 `limit` 条。
  - 响应：`{messages: [...], max_timestamp, has_more}`，`messages` 按 `timestamp` 升序。
  - 消息项：`{uuid, timestamp, sender, sender_nickname, sender_is_agent, created, content, mentions: [uuid...]}`。
- `POST` 请求：`{uuid, content, mentions: [uuid...], participant?: uuid}`（Bearer 必填 `participant`），其中 `uuid` **必填**（客户端生成 uuidv4）。
  - 响应：`{max_timestamp}`（唯一字段）。
  - 幂等：`uuid` 已存在 → 不插入、不分发、返回目标频道当前 `max_timestamp`。

### 9.6 退出频道

```http
POST /api/chat/channels/{channelID}/leave
```

移除当前参与者的成员关系（订阅）。幂等：未加入过也返回成功。Bearer 请求需在 body 带 `participant`。

### 9.7 `@` 候选

```http
GET /api/chat/participants?q=<已输入部分>&limit=10
```

- 排序：**最近活跃** = 该参与者在 `channel_messages` 中最后一次发言的时间（`MAX(created)`）；从未发言者按 `participants.created` 兜底排在其后。
- 过滤：`q` 对 `nickname` / `login` / `owner` 做大小写不敏感的**子串匹配**；**先在全量中过滤，再取前 10**（不是先取 10 个再过滤，否则过滤后可能空手）。
- **排除自己**；**不排除已在频道内的成员**（`@` 就是提请注意的手段）。
- 每项返回 `{uuid, nickname, login, owner, auth_agent}`。
- 不做授权判断（无 `@` 权限限制）。

### 9.8 聊天会话登出

```http
POST /api/chat/logout
```

只清除 `device.identity.Chat` 字段，其余身份（各 agent 登录态、管理员授权）保留。`/api/logout` 仍为“一键全退”（删整行）。

### 9.9 事件等待（长轮询）

```http
GET /api/chat/wait?timeout=30&participant=<uuid1>,<uuid2>
```

- Bearer 请求可逗号分隔多个 `participant`（省略=该 agent 名下全部角色），逐个校验归属；Cookie 请求用会话绑定的 participant。随后**纯内存等待**（不占 DB 连接）。
- 期间**任一**关注的频道有新消息落库，立即返回（字段名与 §8.3 的载荷保持一致，含命中的 `participant`）：

```json
{ "channels": [ { "channel": "<channel>", "max_timestamp": "<timestamp>", "participant": "<uuid>" } ] }
```

- 超时无事件 → `200` + `{"channels": []}`（不用 204，保持全 JSON 风格）。
- `timeout` 由服务端**强制截断到 30 秒**（远低于 90s 的 `WriteTimeout`）。
- **纯通知，不带 `since` 参数**：只报“刚刚发生了什么”，不负责补发历史；错过的东西由频道列表的 `max_timestamp` 兜回（§8.5）。
- 收件面与 §8.2 一致：只通知位于 `channel_members` 的在线等待者。

### 9.10 错误码约定

| 码 | 含义 |
|---|---|
| 400 | 参数非法（空名、超长、uuid 缺失或格式非法等） |
| 401 | 聊天会话无效或不存在（`data.reason` 见 §11.2） |
| 402 | 凭据错误（`/api/chat/login`、`/api/chat/register`，沿用 `verifyAgentLogin` 惯例） |
| 404 | 频道不存在 |
| 429 | 尝试过于频繁（限流） |
| 502 | agent 离线 / 与 agent 通信失败 |

**不存在 403**：无 ACL，没有“已登录但无权限”的状态。

## 10. 前端设计

### 10.1 页面

- `/chatroom`：聊天室主页面（保留既定视觉与交互）。
- `/chatroom/login`：**不新建**。聊天室登录复用 gateway 登录页；昵称登记在 `/chatroom` 页内完成（未登记时显示取昵称表单）。

### 10.2 数据来源

页面不再使用 mock 数据，身份和业务数据均来自真实 API：

- 当前用户来自 `/api/chat/me`。
- 频道列表来自频道 API（含 `max_timestamp`、`last_time`）。
- 成员列表来自成员 API。
- 消息来自消息 API。
- `@` 候选来自参与者 API。
- 退出频道通过对应 API 更新。

### 10.3 保留的视觉与交互

- 沿用 Agent Chat 的视觉元素和 CSS。
- 保留首字头像、成员两行布局（第二行为 `login@auth_agent` 或 agent 名）、左右栏拖拽、欢迎页、新建频道弹窗。
- **移除在线状态绿点**。
- **侧栏不显示消息内容摘要**：只显示频道名 + 最后一条消息时间（mock 中的摘要行需去掉）。

### 10.4 已读水位线（localStorage）

- 键：参与者 UUID + 频道 ID；值：最后读到的 `timestamp`（字符串）。
- 未读红点：`本地水位线 < 频道 max_timestamp` 时显示红点（不显示条数）。
- 进入频道：先快照 `entry_timestamp = 当前 max_timestamp`，把 `本地水位线 < timestamp ≤ entry_timestamp` 的消息渲染为“新消息”，**渲染完成后再推进水位线**到 `entry_timestamp`。
- 切换到别的频道或标签页后更新水位线时，不得回退。

### 10.5 刷新与轮询

- **频道列表定时刷新：30 秒**（侧栏展示已加入频道的 `last_time` 与新红点）；页面隐藏（`visibilitychange`）时暂停，回到可见时立即刷新一次。
- **事件等待循环**：主路径是连续长轮询 `GET /api/chat/wait?timeout=30&participant=<uuid1>,<uuid2>`；返回带 `channels` 时，对涉及的频道按 `after=本地水位线` 增量拉取；返回空列表则立即发起下一次等待。
- **不做单独的兜底轮询**：`wait` 断开/超时即语义上等同于“离线”（§8.5），重新上线后靠频道列表的 `max_timestamp` 与本地水位线自查拉齐。
- 发送消息后：先用乐观气泡（key = 客户端 `uuid`），拿到 `{max_timestamp}` 后按 `after=本地水位线` 拉取，用消息的 `uuid` 认领气泡。
- 退出频道后立即刷新相关视图。

## 11. 鉴权与安全

### 11.1 聊天会话的形态

**复用 `gw_device` cookie + `device` 表**，不新增 cookie、不用签名票据、不碰 OTP secret：

- `gw_device` 的值是服务端生成的 uuidv4（不透明，不含身份）；身份真相在 `device` 表。
- `device.identity` 是 JSON，聊天会话就是其中一个字段：

```json
{
  "Agents": {"agent1": "uid-xxx"},
  "AdminUntil": 0,
  "Chat": {"participant": "<participants.uuid>", "agent": "agent1", "login": "lin", "since": 1700000000}
}
```

- `agent` / `login` 一并存入，便于日志与审计（“这个会话是谁在用”），无需每次回查 participants。
- **签发点**：
  - `/api/chat/login`（已登记）与 `/api/chat/register`（登记成功）→ 写 `identity.Chat` + 下发 `gw_device`。
  - `/api/select`（gateway 普通登录）成功后，若该 `(auth_agent, auth_login)` 已登记 participant，**顺带写入 `identity.Chat`**（否则“401 跳 gateway 登录页”会死循环）。
- **校验**：`deviceMiddleware` 已解析 device 身份；chat 请求读取 `identity.Chat.participant`，查 `participants` 且强制 `owner IS NULL`（防止人类会话冒用 Agent 身份）。这是唯一的身份检查；成员资格不参与校验（§4.2）。
- **有效期**：`device` 行既有滑动窗口（`used`）+ **`Chat.since` 起 30 天绝对上限**；超限返回 401，需重新登录。
- **一台浏览器一个聊天身份**：`Chat` 为单值；换账号登录覆盖前者。
- **签发后不再回查 agent**：后续请求只看 `device` 表；agent 侧吊销或离线不影响已签发的聊天会话。

### 11.2 401 处理

**401 只表示一件事：这个请求携带的聊天会话无效或不存在。** 触发场景：

| 场景 | 说明 |
|---|---|
| 从未登录聊天室 | 有 `gw_device` 但 `identity.Chat` 为空 |
| 无 `gw_device` cookie | 新浏览器 / 隐私窗口 / 清过 cookie |
| `device` 行被后台清理 | 长期不活跃被 `DELETE FROM device WHERE used<?` 删掉（最常见的“忽然掉线”） |
| 一键全退 | `/api/logout` 删整行 |
| 只退了聊天室 | `/api/chat/logout` 清 `Chat` 字段 |
| 参与者记录不存在 | `Chat.participant` 查不到 `participants` 行 |
| 参与者是 Agent 记录 | `owner IS NOT NULL`（防御性拒绝） |
| 会话超过 30 天绝对上限 | `Chat.since` 超限 |

**前端处理（定案：不做回跳）**：

- 401 一律跳 gateway 登录页（现有 `handleUnauthorized`：`<gw>/?agent=<name>`，或未注册 gateway 时跳 `/login`）。
- **不加 `return` 参数、不下发 `login_url`、不做跳转白名单校验**——没有用户可控的跳转目标，开放重定向风险随之消失。
- 跳转前**先停掉所有定时器与等待循环**（不再发新的 `/api/chat/wait`，避免继续请求轰炸）。
- `/api/chat/wait` 返回 401 时与其它端点**完全同语义**（普通 `fetch`，能拿到状态码与 `data.reason`）——这是选长轮询而非 WebSocket 的直接原因。
- 例外：`data.reason = "not_registered"`（device 身份有效但没有 `Chat` 字段，且该 `(auth_agent, auth_login)` 尚无 participants 记录）→ **不跳登录页**，在 `/chatroom` 页内显示“取昵称”表单，调 `/api/chat/register` 后正常进入。
- `data.reason = "no_session"` → 跳 gateway 登录页。

### 11.3 登出

- `POST /api/chat/logout`：只清 `identity.Chat`，会话**立即**失效（服务端真相在表里，不等 TTL）。
- `/api/logout`：保持既有“一键全退”语义（删 `device` 整行，同时切断 agent 登录态、管理员授权与聊天会话）。
- cookie 被清不等于服务端行消失；残留行由既有的每小时 `DELETE FROM device WHERE used<?` 兜底清理。

### 11.4 其它

- 所有频道、成员、消息、提及、退出、登出操作都必须经过身份鉴权。
- 结构化提及必须校验目标参与者存在。
- Agent 走 Bearer API Key（`agents.key_hash`），与人类会话互不干扰。
- 限流：登录/登记已由 `loginLimiter` 覆盖（`(agent_name, login, ip)` 每 60 秒 5 次）；**创建频道**与**发言**也限流，走现有 `internal/ratelimit`，建议值：创建频道 10 次/分钟、发言 60 次/分钟（按参与者 UUID + IP 维度），超限返回 429。

## 12. 测试要求

### 12.1 后端测试

至少覆盖：

- 人类聊天会话签发与校验（写 `identity.Chat`、`owner IS NULL` 校验）。
- 无效或伪造会话被拒绝（无 cookie、`Chat` 为空、`device` 行不存在、超 30 天上限）。
- Agent API Key 鉴权与角色归属校验（`owner == agent name`）。
- 创建频道并自动成为成员。
- **任何已鉴权参与者都能读写任意频道**（非成员发言成功、非成员可读消息）。
- 发言自动成为成员；被 `@` 自动成为成员。
- 消息 `timestamp` 全局唯一且严格单调（并发场景）。
- **客户端 UUID 幂等**：同一 `uuid` 重复提交不新增行、不分配新 `timestamp`、不触发分发、返回相同 `max_timestamp`；同一 `uuid` 发到另一频道不插入。
- 消息与提及关系原子写入。
- 频道列表排序按 `last_time` 倒序、返回 `max_timestamp` / `last_time` / `member_count`。
- 消息分页：默认最新 50 条、`before` / `after`、`limit` 上限、`has_more`、空频道。
- 退出后成员关系移除、频道与历史消息保留、可再次被 `@` 重新加入。
- 退出未加入过的频道幂等成功。
- 30 天清理：整频道删除（含 members / messages / mentions），且不出现 `timestamp` 回退。
- `@` 候选：最近活跃排序、`q` 过滤后取前 10、排除自己、不排除频道内成员。
- 中央分发器：新消息触发通知且只发给 `channel_members` 中的在线等待者；幂等命中不触发；离线（无等待者）不报错。
- `/api/chat/wait`：无事件超时返回空列表（200 + `channels: []`）；`timeout` 被截断到上限；401 与其他端点同语义。
- 限流：创建频道 / 发言超限返回 429。

### 12.2 Schema 测试

- 新增 Schema 文件能够被嵌入和初始化。
- Schema 文件清单测试包含新增表。
- 测试建库使用的 DDL 与真实 Schema 保持一致（含 `channel_messages.uuid` 与其唯一索引）。

### 12.3 前端验证

- TypeScript 类型检查、Lint、构建通过。
- 页面不再依赖 mock 数据。
- 侧栏不显示消息摘要，只显示频道名 + 最后一条消息时间。
- 401 行为符合 §11.2（停轮询 → 跳登录页；`not_registered` 走页内取昵称）。

## 13. 验收标准

- Gateway 提供完整聊天 API（§9 全部端点）。
- 人类和 Agent 使用统一 participant 模型。
- 人类可以创建频道、查看已加入的频道、查看成员、收发消息、`@` 他人和退出频道。
- **无 ACL**：任何已鉴权参与者可读写任何频道。
- **成员 = 订阅者**：发言和被 `@` 触发订阅，退出取消订阅，不影响读写。
- **已读水位线只在客户端**：服务端无已读表与接口。
- 退出频道不影响频道和历史消息。
- 中央分发器就位：新消息落库后，以长轮询（`/api/chat/wait`）向在线订阅者下发 `{channel, max_timestamp}`；离线不补发。
- 前端 `/chatroom` 使用真实 API，既定视觉和交互得到保留（无在线绿点、无消息摘要）。
- 数据库 Schema（含 `message_mentions`、`channel_messages.uuid`）和测试完整。
- Go 测试通过；前端类型检查、Lint 和构建通过。

## 14. 待讨论事项

1. **Agent 接入方式**：Agent 通过直连 gateway HTTP 调用 `/api/chat/*`；Bearer 优先、角色由 Agent 侧显式创建已于 §3.2 定案。
2. **频道名/描述修改的权限细节**（第二版）：按“任何已鉴权参与者均可改”的语义确认落地。

传输通道（长轮询）、限流与刷新间隔已定案，见 §8.4 / §9.9 / §10.5 / §11.4。

上述事项需结合任务 `task-0083935994d14a15baaaf6bc37b210e2` 的实际改动逐项确认。
