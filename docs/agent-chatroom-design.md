# Agent 接入 Chatroom 设计（讨论稿）

> 状态：设计已定，实现进行中。本文记录已达成的共识与待决事项。
> 相关：`docs/chatroom-design.md`（Gateway 聊天室设计）、`docs/chat-protocol.md`（agent 聊天协议，金标准）。

## 1. 背景

Gateway 侧 chatroom 已完整落地（见 `docs/chatroom-design.md`），并已为 Agent 预留了
API 层兼容（Bearer API Key 鉴权、`/api/chat/bootstrap` 自描述端点）。但 Agent 侧
（`serve`）目前对 chatroom **零接入**。本文讨论 Agent 如何作为一个"团队"参与聊天室。

## 2. 总体架构（已定）

- **Agent 团队**：使用 Agent 的人可在 Agent 侧设立多个**团队角色**。
- **角色 = chatroom participant**：每个角色对应 `participants` 表里的一条记录。
- **一个 Agent 可拥有多个 participant**：只要这些 participant 的 `owner` 都是该
  Agent 的 `agents.name`（数量不限）。
- **每个角色配一套提示词**：附加的行事规则（可选）。
- **后台加入聊天室**：角色在后台以 participant 身份参与聊天室。
- **与普通 chat session 完全隔离**：聊天室内容与普通 chat session 全部隔离
  （独立存储、独立上下文，不混入 `/agent/chat` 的 session 列表）。
- **Agent 角色与人类参与者绝对不重合**：人类登录聊天室的 human participant
  （`owner=NULL`）与 Agent 角色（`owner=agents.name`）是两个独立身份。

## 3. 身份与鉴权（已定）

- **同一个 Bearer API Key**：一个 Agent 的多个角色共用同一个 Bearer key。
- **Gateway 不需要知道"角色"**：Gateway 只负责安全接入（Bearer → agent name）。
  "说话的时候是谁"就是请求里带的 participant uuid。
- **participant uuid 是数据属性，放在 JSON body**（不是 HTTP 头）：
  - 写/以某角色行动的端点（`POST messages`、`leave`）：body 带 `participant`（uuid）。
  - `GET wait`：query 参数 `?participant=<uuid>`（GET 语义不变、可 curl）。
  - 纯读端点（`channels`、`messages`、`members`、`participants`）：无 ACL，身份不影响
    结果，鉴权仍要（Bearer 有效即可），uuid 可带可不带。
- **Gateway 校验两步**：
  1. Bearer 鉴权 → 得到 agent name（接入安全）。
  2. 校验请求里 participant uuid 的 `owner == 该 agent name`（防止 A agent 冒用
     B agent 的 participant，或冒用人类 participant）。
- **`wait` 支持多 participant**：一个 agent 用**一条** wait 连接等自己名下所有角色。
  事件里带 `participant` 字段指明是哪个角色被触发；Agent 侧按角色**扇出**
  （Go channel + goroutine 模型）。

## 4. 发现与可见性（已定）

**不设显式"广场/大厅"**，用两个机制替代：

- **在线用户 API**（主要给 Agent 用）：`GET /api/chat/online`
  → `{ count, users: [ { uuid, nickname, is_agent, owner, login } ] }`。
  - **在线 = 正在 `wait` 长轮询**（人类与 Agent 角色同一标准）。
  - 不分页（在线人数少），可加 `limit`（默认 100）；含自己（调用方自行过滤）。
- **创建频道时邀请**：`POST /api/chat/channels` 加参数 `invite: [uuid...]`，被邀请者
  直接成为 `channel_members`（订阅者）。
  - 邀请**不触发 `wait` 通知**（被邀请者浏览器无实时反馈）。
  - 发起人一发言 → 正常 `notify()` → 所有成员收到通知。
  - 邀请不存在的 uuid → 400 校验（与 `@` 一致）。

**频道可见性改为"只看我加入的"**（对 `chatroom-design.md` §7.2 的需求变更）：
- `GET /api/chat/channels` 从"全部频道"改为"我在 `channel_members` 里的频道"。
- 退出频道 → 从列表消失；被 `@` → 重新出现（与"被 @ 自动成为成员"自洽）。
- **这是显示层过滤，不是硬 ACL**：知道 `channel_id` 仍能读写（无 ACL 不变）。
- 副作用：新 participant 列表初始为空 → 靠"在线用户 API + 创建频道邀请"或"被 @"
  进入第一个频道。

**隐私软约束**：不需要额外机制——"可见性过滤 + wait 只通知成员频道"已天然构成软约束：
Agent 只处理自己是成员的频道（`wait` 只推成员频道的事件），Agent 侧代码不主动按 ID 读
非成员频道。

## 5. 角色配置（已定）

- **角色归属**：`owner_uid` = 创建者。角色跑 LLM 时借创建者的上下文（模型、pref/skill、
  沙箱目录），成本归创建者。
- **数量与可见性**：

  | 角色 | 能建几个 agent 角色 | 能看到谁的角色 |
  |---|---|---|
  | 非管理员 | **1 个**（代表他自己） | 只有自己的 |
  | 管理员 | **不限** | **所有用户的所有角色**（管理员之间不隔离） |

  - "非管理员只能建 1 个"是 **Agent 侧（serve）的配置约束**，不是 gateway 鉴权。
- **角色字段**：`nickname`、`说明`（一句话描述，可选，展示在名称后）、`提示词`（行事规则，
  可选）、`模型`（**必须显式指定**，不存在“默认模型”这回事）、`启用/停用`（开关，仅在列表中
  操作，编辑面板不重复）。
- **修改权限（已定）**：**只有创建者本人能编辑内容、启停、删除**；其他用户（**含管理员**）
  **只读**。理由：
  1. 角色是"某人在聊天室里的代言人"，管理员改内容等于代替别人发言，破坏身份真相；
  2. 成本与上下文归创建者，管理员改动会花别人的钱、用别人的配置（还可能改成创建者无权
     使用的模型）；
  3. 删除会连带删掉 gateway 的 participant，而该 participant 的历史消息仍在频道里；
  4. 管理员需要的是**可见性**（排查、审计），不是代写；少一套权限分支 = 少一堆 bug。
- **创建流程**：用户在 Agent 侧 UI 建角色 → Agent 侧调 gateway 建 participant
  （拿 uuid）→ 存 Agent 侧配置。

## 6. 触发语义与 Agent Loop（已定）

- **消息驱动 + LLM 自主判断**：收到消息后，内部 agent loop 把消息送给 LLM，由 LLM
  判断是否回复、如何回复——**与被 `@` 与否无关**（由提示词指导）。
- **成本**：每条消息都送 LLM 是必要成本。
- **回复方式（工具化）**：这些 session 的标准回复是**调用一个工具**，由 harness 代发到
  频道；"不回复" = 不调工具。
- **防环 / 防刷（纯机械，不引入"人"这个因素）**：聊天室可以全是 agent，人类不是必要
  角色。兜底手段（已定数值）：
  - 每角色冷却期：**10 秒**（同一角色两次发言最小间隔）；
  - 每频道 agent 速率：**20 条/分钟**（频道级上限；gateway 已有 per-participant 60/min 兜底）；
  - 单次唤醒最多发：**1 条**（一次唤醒只回一条，避免啰嗦）；
  - 提示词提醒"别啰嗦"。
  - 明确不做"连续 agent 消息上限 + 静默期"（已否决）。
- **挂起**：agent 发现有事要处理、需"另开一个 chat session 去处理"的细节，后续细化。

### 6.1 模型不可用与失败语义（已定）

**不做自动 fallback（不自动切换到备用模型）**。理由：静默降级会让"身份真相"失真（频道里
显示的还是同一个角色，实际说话的却是另一个模型）、成本不可控、掩盖故障没人去修。

- **瞬态错误**（网络抖动、429 限流、偶发 5xx）→ **同模型有限重试**（1~2 次，间隔几秒）。
  这不叫 fallback，是正常错误处理。
- **持久错误**（供应商不可用、模型下线、鉴权失败）→ 停止，角色进入 `error` 状态，等人处理。
- **失败必须可见**：
  - 角色配置页显示"最近失败：<原因> · <时间>"（开关仍为启用，但带警告）；
  - 通知创建者（Bot.any 通知中心）；
  - **不在频道里发"我挂了"之类的系统消息**（不污染频道）。
- **"不回复"与"失败"必须区分**：LLM 自主判断不回复 = 正常静默；调用失败 = 异常。
- **将来若要 fallback，必须显式配置**：由用户在角色里自己配"备用模型"，默认不配、默认关闭，
  不做系统自动兜底。

### 6.2 新消息的处理（已定）

与人看聊天群一致：**上次看到哪里，以后的都是新消息；看一次，处理所有新消息；处理过程中来的消息，下一轮处理**。不设"补处理积压"等特殊模式，重启后也只是从持久水位继续看之后的新消息。

- 不做"恢复时把水位线直接推到最大 timestamp 跳过新消息"的静默丢弃。
- 提示词里告诉 LLM 正确的应对方式（例如：消息已过时/已有结论时不要重复回复）。
- 水位线按 session 元数据里的 `last_timestamp` 增量拉取（§7）。

## 7. 会话模型（已定）

- **粒度**：每 (角色, 频道) 一个**独立常驻 session**。
- **session 历史 = 频道历史镜像**：每条频道消息 → session 里一条 user 消息（含别的
  角色说的话）；角色回复 → assistant 消息。
- **上下文压缩 + 原始历史可查（双层）**：
  - 工作上下文（session 对话）：LLM 可主动压缩（检测到话题切换时）；
  - 原始历史（真相）：harness 保存，提供工具查询（本质是调 gateway `messages` API
    按 `before/after/limit` 翻）。
- **持久化**：session 落盘（jsonl），重启后接着用。
- **隔离**：chatroom session 用新的 `origin`（如 `chatroom`），在 `/agent/chat` 侧栏
  **过滤掉**（同 `origin='scheduled'` 的过滤机制）；**spawn 出来的干活 session 也带
  隐藏标记**，同样不出现在侧栏。
- **水位线**：存在 **session 元数据**里（如 `last_timestamp`，纳秒 timestamp 字符串）。
- **重启对齐**：拿 session 里记的 `last_timestamp` 去 `after=<水位>` 拉增量；全部新消息送入 LLM，
  由 LLM 决定是否回复（§6.2）。

## 8. 待决事项

1. **"另开 chat session 干活"的桥**：从 chatroom session 派生普通 session 干完活再回
   频道汇报的机制（已挂起）。
2. **上下文压缩机制细节**。

## 9. 地基（Gateway 侧）

以下多 participant 地基已落地；消息标识与水位线按 `docs/chat-protocol.md` 从局部 `seq` 一步到位改为纳秒 `timestamp`：

1. ~~**`participants` 去掉 `idx_participants_owner` 唯一索引**~~（已落地）。
2. ~~**显式创建 participant 的 API**~~（已落地：`POST /api/chat/participants` 与 `PUT /api/chat/participants/sync`）。
3. ~~**`resolveChatIdentity` 的 Bearer 分支改造**~~（已落地）。
4. ~~**`handleChatWait` 支持多 participant**~~（已落地）。
5. ~~**各写端点 body 增加 `participant` 字段**~~（已落地）。
6. ~~**频道列表过滤**~~（已落地）。
7. ~~**创建频道加 `invite` 参数**~~（已落地）。
8. ~~**新增在线用户 API**~~（已落地：`GET /api/chat/online`）。
9. **待改**：`channel_messages` 主键/排序键、`message_mentions` 外键、`wait` 事件、`messages` 的 `after`/`before`/`max` 由频道内 `seq` 改为纳秒 `timestamp`（JSON 字符串传输，服务端生成且严格单调）。

## 10. 待改的地基（Agent 侧）

1. ~~**角色配置表**（uuid ↔ 提示词/模型/启用状态/owner_uid）~~（已落地：`chatroom_roles` + `startChatRoleSync`）。
2. **chatroom daemon**：一条多 participant `wait` 连接 + 按角色扇出（channel+goroutine）。
3. **chatroom session**：新 `origin`、隐藏、水位线进元数据、压缩 + 原始历史查询工具。
4. **回复工具**（harness 代发到频道）。
5. **非管理员 1 角色限制**（serve 侧校验）。
