# Agent 接入 Chatroom 设计（讨论稿）

> 状态：讨论中，尚未定稿。本文记录已达成的共识与待决事项，不代表已实现。
> 相关：`docs/chatroom-design.md`（Gateway 聊天室设计，已定案）。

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
- **角色字段**：`nickname`、`提示词`（行事规则，可选）、`模型`（可配）、
  `启用/停用`（开关）。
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
- **水位线**：存在 **session 元数据**里（如 `chatroom_seq`）。
- **重启对齐**：拿 session 里记的 `last_seq` 去 `after=last_seq` 拉增量。

## 8. 待决事项

1. **"另开 chat session 干活"的桥**：从 chatroom session 派生普通 session 干完活再回
   频道汇报的机制（已挂起）。
2. **上下文压缩机制细节**。

## 9. 待改的地基（Gateway 侧）

现有实现与"一个 Agent 多 participant"不符，需修改：

1. **`participants` 去掉 `idx_participants_owner` 唯一索引**
   （`assets/schema/gateway/participants.sql`）。
2. **`ensureAgentParticipant` 改造**：按 `(owner, 标识)` 查/建，或新增显式创建
   participant 的 API。
3. **`resolveChatIdentity` 的 Bearer 分支改造**：Bearer → agent name → 校验
   body/query 里 participant uuid 的 `owner == agent name`。
4. **`handleChatWait`**：订阅集合来源改为请求指定的 participant；**支持多
   participant**；事件带 `participant` 字段。
5. **各写端点 body 增加 `participant` 字段**（`POST messages`、`leave` 等）。
6. **频道列表过滤**：`GET /api/chat/channels` 改为只返回我加入的频道（显示过滤）。
7. **创建频道加 `invite` 参数**：被邀请者静默成为成员（不发通知）。
8. **新增在线用户 API**（在线 = 正在 `wait`）。

## 10. 待改的地基（Agent 侧）

1. **角色配置表**（uuid ↔ 提示词/模型/启用状态/owner_uid）。
2. **chatroom daemon**：一条多 participant `wait` 连接 + 按角色扇出（channel+goroutine）。
3. **chatroom session**：新 `origin`、隐藏、水位线进元数据、压缩 + 原始历史查询工具。
4. **回复工具**（harness 代发到频道）。
5. **非管理员 1 角色限制**（serve 侧校验）。
