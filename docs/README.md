# Bot.any

> from seed to solution  
> Web based AI assistant

---

## 一、项目简介

Bot.any 是一个 **AI Agent 工具**，以聊天为核心界面，承载个人助手、代码协作、知识库、任务自动化等用途。

开发原则：

- **MVP 优先**：首版功能最小化，快速验证可用性。
- **逐步迭代**：高级功能（模型切换、定时任务等）后续添加。
- **零摩擦启动**：新会话直接是空白聊天界面，无欢迎页、无引导、无建议。
- **页面隔离**：采用 MPA（多页面应用），每个页面独立 JS 上下文，调试简单。

---

## 二、产品定位与需求

### 2.1 核心用途（地位平等）

| # | 用途 | 触发方式 |
|:---:|:---|:---|
| 1 | agentic coding | 人主动 |
| 2 | 个人知识库 / 外脑 | 人主动 |
| 3 | 特殊任务（调研、数据处理等） | 人主动 |
| 4 | 定时任务（每日新闻汇总等） | 自动 |

所有产物都是 **session**，不设固定 kind 分类，按动态装配（极简底座 system prompt + pref/skill 覆盖参数）。

### 2.2 设计哲学

- **session 是第一公民**：所有产物都是 chat session。
- **用途不是入口**：各类用途没有独立的 UI 创建入口，全靠“+ 新会话”。
- **文件管理是横切能力**：所有 session 都可能涉及文件，但不是每个 session 都必须有文件。
- **次要功能召唤式展开**：文件抽屉、操作菜单等不常驻主界面。
- **session 间完全隔离**：不跨 session 比较或操作文件；切换 session 时主区域重置。

### 2.3 功能现状

**界面与交互**

- 初始化向导（`setup`）、登录/登出（`login`）
- 聊天主界面（`chat`）
  - 消息展示（Markdown + KaTeX + 代码高亮 + thinking 段分离渲染）
  - 多会话侧边栏（按时间分组：今天 / 昨天 / 本周 / 30 天内；活跃 session 呼吸红点）
  - 创建、切换、删除 session；开新会话可在当前项目目录下直接创建
  - 主题切换（深色 / 浅色）
  - 文件抽屉（桌面端侧滑、移动端 bottom sheet）+ 文件 preview / diff tab
  - 未读 session 高亮（绿底）
  - 消息导航（↑↓ 在 user 消息间跳转 + 位置计数器）
  - tool call 卡片折叠，展开时按需拉取完整 arguments / result
  - LLM 输出中"插嘴"：消息入队，当前轮结束后与下一轮合并注入
- 设置页面（`/settings`，新 Tab 打开）
  - 账户管理（当前用户 / 用户列表）
  - 服务配置：LLM vendor / model 管理 + 上游模型列表拉取 + 连通性校验 + vendor 自定义 HTTP header（extra_hdr）
  - 模型选择：按用户分配可用模型（每个用户可用哪些模型）
  - 系统提示词管理（编辑聊天底座 system prompt）
  - 工具配置（第三方工具 API key，敏感值脱敏展示）
- Gateway 控制面页面（`gw`）：登录、agent 列表、选择跳转

**会话与数据**

- 后端持久化：SQLite（users / sessions / session_paths / vendors / models / pref / skill / notifications / token_usage / escape_audit / config / device / agents / artifacts / scheduled_tasks / schedule_exec / tasks / task_steps / task_docs）+ jsonl（每 session 历史消息）
- WebSocket 流式响应（`github.com/coder/websocket`），多 session 并行订阅 + chunk 续传
- 文件上传（`/upload`，基于 `go.xrfang.cn/goup`）：任意文件类型分片上传 + 删除
- 异步 session 标题生成（系统任务 `title`）
- 提示词管理：system prompt section 化动态组装 + provider dialect 适配（不同供应商的 system prompt / thinking / tool calling / 温度 / 思考强度等参数映射）
- 会话清理与归档：自动清理超过 N 天的非活跃 session；session 历史 jsonl tar.gz 归档；完成态任务 24 小时自动回收
- 历史 meta 查询：session 级 token usage 统计（prompt / completion / cached / reasoning tokens）+ per-turn 显示 model + tokens + 耗时
- 历史游标分页：长会话按 tail / cursor 分批加载（`GET /api/sessions/{id}` 支持 `tail` / `before` 参数）

**Agent 能力**

- 工具箱（`serve/agent.go` setupToolbox）：FileSystem（pathguard 读写分权）、HTTPClient、Time、Browser（fetch / screenshot，rod+stealth）、SQLite、Sandbox（landlock + namespace）、ImageRead、Web 搜索（博查 SERP，未配 key 时不挂载）
- 项目级记忆：`.botany/`（扁平经验笔记）摘要注入 system prompt，正文按需加载
- 技能 / 偏好注入：skill（FS 正文 + DB 索引）与 pref（全量入 DB）按 usage 排序取 top-20，注入「name: 描述」清单段，正文由 `skill_load`（skill）/ `pref_load`（pref）工具按需装载（正文随工具响应返回本回合可读；`kind:name` 按时间序追加到会话级 `pref_skill.idx`，下次任务切换后重建 `pref_skill.ctx` 由 sysAug 注入系统提示词末尾）；写侧收拢为 `skill_manage` / `pref_manage`（action ∈ save/delete/list，list 返回索引不含正文）（设计见 `docs/skill-pref-pipeline-design.md`）
- 多机远程接入：gateway 控制面 + 数据面 TCP 转发，agent 现有服务零改造
- 沙箱 PATH 含 `/root/bin`；`/root` 为用户跨 session 共享目录

### 2.4 未来扩展

- ~~历史压缩~~（已搁置：工作流不需要；其中的历史加载优化已独立落地）
- 上下文管理
- 用户级记忆体系（偏好 / 身份 / 跨项目通则；设计进行中，尚无代码）
- 自我质量监控（jsonl 扫描 → 通知出口）
- 定时任务自动创建与执行
- 独立文件管理页面
- 代码浏览页面
- 浏览器能力增强（登录态持久化、点击/输入交互）
- 实际发送的 system prompt 完整内容回查（当前仅落 per-turn token 与耗时，未存 prompt 正文）

---

## 三、技术架构

### 3.1 后端

| 组件 | 选择 | 说明 |
|:---|:---|:---|
| 语言 | Go 1.27 | go.mod `go 1.27.0` |
| CLI 框架 | `urfave/cli/v3` | 命令行入口（serve / gateway / register / reset / config / install） |
| HTTP 框架 | `go.xrfang.cn/hap/v2` | API 路由与参数处理 |
| WebSocket | `github.com/coder/websocket` | chat 流式通道（`/ws`）+ gateway 控制面（`/conn`） |
| 认证 | device 双 Cookie | 访问令牌（见 `.botany/device-identity.md`） |
| 数据库 | SQLite（`modernc.org/sqlite`）+ `go.xrfang.cn/dbop/v2` | 本地/嵌入式；schema 由 embed 资源启动时应用 |
| TLS / 证书 | `caddyserver/certmagic` | gateway 公网证书自动签发续期（`internal/certmgr`） |
| 一次性口令 | `pquerna/otp` | agent 首次配对 TOTP |
| 密钥协商 | `internal/keyex`（自实现） | ECDH + HKDF + AES-GCM |
| LLM 客户端 | `go.xrfang.cn/openai` | 多 vendor 统一封装（dialect 适配 / PromptBuilder / 工具调用） |
| 工具层 | `go.xrfang.cn/agentic` | fs / http / browser / sqlite / sandbox / time / search（博查、serper）/ image |
| 沙箱 | `go.xrfang.cn/sandbox` | landlock + namespace 隔离 |
| 上传 | `go.xrfang.cn/goup` | 分片文件上传 |
| 日志 | `go.xrfang.cn/yal` | 结构化日志 + 按大小轮转（见 `docs/logging.md`） |

### 3.2 前端

| 组件 | 选择 | 说明 |
|:---|:---|:---|
| 框架 | React 19 | UI 库 |
| 语言 | TypeScript | 类型约束 |
| 构建工具 | Vite 8 | 多入口 MPA |
| 样式 | Tailwind CSS v4 | 原子类 |
| UI 组件 | shadcn/ui（按需复制源码） | `button`、`input` 等 |
| 路由 | 无 | MPA 不需要 |
| 图标 | SVG | 不使用图标库 |
| HTTP | 原生 `fetch` + 自定义 `useWebSocket` | 不使用 axios |
| Markdown | `react-markdown` + `remark-gfm` + `remark-math` + `rehype-katex` | 含 KaTeX 数学公式 |
| 代码高亮 | `react-syntax-highlighter`（Prism，按需注册语言） | 不引入 monaco / codemirror |

### 3.3 数据共享

| 数据 | 方式 | 说明 |
|:---|:---|:---|
| 认证 Token | Cookie | hap 设置/读取；device 双 cookie 体系（见 `.botany/device-identity.md`）；agent 侧 cookie 名 `device_<agent名>`，gateway 侧 `gw_device` |
| 主题偏好 | localStorage | 跨页面持久化 |
| 侧边栏/抽屉宽度 | localStorage | 用户自定义 |
| 会话元数据 | SQLite `sessions` 表 | 标题 / 未读 / 置顶 / 来源等 |
| 会话授权路径 | SQLite `session_paths` 表 | per-session 文件抽屉 |
| 历史消息 | jsonl 文件 `<root>/users/<login>/<sid>/history.jsonl` | session 维度隔离，runChat 时通过 `history.Folder` 绑定 |
| 上传文件 | `<root>/users/<login>/<sid>/uploads/` | 与 session 同生命周期；任意文件类型 |
| 归档数据 | `<root>/users/<login>/<yyyy-mm-dd>/` | session 历史 jsonl 的 tar.gz 归档 |
| 用户级沙箱 | `<root>/users/<login>/sandbox` | 跨 session 共享，沙箱内 bind-mount 为 `/root` |
| chat 实时流 | `chat.SessionSink`（in-memory） | 每个 session 一个，fan-out 给所有 ws 订阅者，含 chunk / tool / meta 三通道 + replay buffer |
| 全局配置 | SQLite `config` 表 | 日志参数（`log.*`）、agent 注册信息（`agent.reg_*`）、gateway TOTP secret（`gateway.otp.secret`）、工具 API key（`toolkey.*`，`redacted=1` 脱敏） |
| Agent 注册表 | SQLite `agents` 表 | 仅 gateway 使用（在线状态不落库，内存维护） |
| 项目级记忆 | `<project_root>/.botany/` | 跟项目 git 走：扁平经验笔记 |
| 技能 / 偏好 | `skill` / `pref` 表 + `<serve 数据目录>/skills/` | skill 正文入 FS、索引入 DB（派生缓存）；pref 全量入 DB；top-20 注入清单，正文由 skill_load / pref_load 按需装载（正文随工具返回，kind:name 记入会话级 pref_skill.idx，下次切换重建 pref_skill.ctx → 系统提示词末尾） |

---

## 四、关键设计决策

### 4.1 MPA 替代 SPA

- 聊天应用不需要 SPA 的核心优势（无刷新切换）。
- 页面隔离更稳，Agent 更容易实现。
- 调试简单，刷新即重置。
- 符合 VSCode 风格的管理页面需求。

### 4.2 WebSocket 替代 SSE

- chat 链路需要**双向**消息（前端 watch / send / cancel + 后端 chunk / tool / error / session-meta / sync / ack），SSE 单向不够用。
- `coder/websocket` 库同时提供 ws 协议层 ping/pong 控制帧（心跳）+ 应用层消息（业务数据），不需要单独搭 SSE。
- 多 session 并行由 `chat.SessionSink` 按 sid 维度的 fan-out 解决，每个 ws 可同时订阅多个 session。

### 4.3 设置页面新 Tab 打开

- VSCode 风格，管理类页面与主聊天界面分离。

### 4.4 文件抽屉嵌入 chat.html

- 附件与当前对话强关联。
- 不需要独立的文件管理页面。
- 桌面端侧滑挤压主区域，移动端 bottom sheet。
- 抽屉路径存在 `session_paths` 表，每个 session 独立；后端按 sid 加载并拼进 system prompt，工具调用时由 pathguard 校验。
- 条目按 `role` 区分语义：`proj`（项目目录，可写）、`home`（用户 HOME，可写）、`hist`（会话历史，只读）、`""`（普通授权目录，只读）。

### 4.5 聊天输入框回车行为

- **Enter 发送 / Shift+Enter 换行**：当前采用的主流方案。
- 配合 `e.nativeEvent.isComposing` 兜底，防止 IME 候选词阶段误触发。
- 更复杂的防抖/撤销方案暂不实装，待真实用户反馈后再评估。

### 4.6 per-session cancel 注册表

- runChat 启动时 `Register(sid, cancel)`，结束 `Unregister(sid)`；前端 cancel 消息走 `Cancel(sid)`。
- ctx 与 ws 连接解耦（`context.Background()`），保证切 tab / 关浏览器不影响正在跑的 chat。
- 在 `/api/sessions` 列表中暴露 `streaming` 字段（查 `IsActive(sid)`），重载前端能立刻恢复 sidebar 红边条 + send 停止按钮。

### 4.7 session 路径与沙箱

数据根 = `--workdir`（默认 `~/.local/share/botany`），用户目录为 `<workDir>/users/<login>/`。

- `chat/ask` 使用 botany 内部隐式 workdir（`<workDir>/users/<login>/<sid>/workdir`）作为 Home。
- `code/task/tutor` 需要用户通过 picker 选择一个真实项目目录作为 Home。
- 每个 session 额外写入两条系统预置路径：
  - `home`：`<workDir>/users/<login>/sandbox`，沙箱内 bind-mount 为 `/root`，跨 session 共享。
  - `hist`：`<workDir>/users/<login>`，作为会话历史/用户数据目录，只读。
- 沙箱通过 landlock 限制 LLM 只能访问授权路径，防止越权读写；`/tmp` 映射到沙箱目录下 `tmp/`。
---

## 五、前端开发约束

允许使用的依赖：

- `react`、`react-dom`
- `vite`、`tailwindcss`、`@tailwindcss/vite`
- `clsx`、`katex`
- 自定义 SVG icons（位于 `frontend/components/icons/`）
- `react-markdown` 生态（`remark-gfm` / `remark-math` / `rehype-katex`）
- `react-syntax-highlighter`（Prism，按需注册语言）
- `katex`（数学公式）
- shadcn/ui 组件（按需复制源码到项目）
- 必要的 `@types/*` 类型包

禁止使用的依赖：

- 工具函数库（lodash、dayjs、axios 等）
- 图标库（lucide-react、react-icons 等）—— 用 SVG
- UI 组件库（antd、mui 等，shadcn/ui 除外）
- 状态管理库（redux、zustand 等）
- 路由库（react-router-dom 等）
- 图表渲染库（mermaid 等）—— 暂不引入
- 代码编辑器（monaco / codemirror 等）

技术要求：

- 使用 TypeScript。
- 使用 Tailwind CSS class 写样式，不手写原生 CSS。
- 浏览器原生 API 优先：`fetch`、`Date`、`URLSearchParams` 等。
- WebSocket 用自封装 `useWebSocket` hook，不直接用浏览器 `WebSocket` 裸 API。
