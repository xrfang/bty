# serve 后端：session_paths proj 判定规则

---

## session_paths 的 proj 判定规则与陷阱

## 结构

`session_paths` 表每 session 三行系统预置（`insertSystemDrawerRows` 按 proj → home → hist 顺序插入，id 递增）：

- **proj**：项目目录。code/task/tutor 为真实项目路径；chat/ask 为派生的 `<workDir>/users/<login>/<sid>/workdir`。
- **home**：`userHomePath(login)` = `<workDir>/users/<login>/sandbox`（沙箱 /root 的物理来源）。
- **hist**：`userDataDir(login)` = `<workDir>/users/<login>`（botany-home）。

## proj 判定规则（两处必须一致）

- `listDrawerEntries`（serve/aux_paths.go）：遍历时 home 行 `return true` **排除**，hist 行只标 Role 仍**参与候选**；最终 proj = 非 home 行中 id 最小者。
- `handleListSessions` 的 SQL 子查询：`ORDER BY (p.path=?), p.id`（参数 `userHomePath`）——只排除 home，hist 保留候选，语义与 listDrawerEntries 一致。

## 陷阱

- **不要同时排除 home+hist**：老 session（只有 home+hist、无 proj 行）时 SQL 会退化为取 id 最小行 = home/sandbox，而 drawer 把 hist 标为 proj，两处不一致且前端会显示误导性的 "sandbox"。
- 老数据（无 proj 行）时两处都退化选 hist（botany-home），这是有意的兜底，不是 bug。
- chat/ask 的派生 workdir 也能被 SQL 取到，但前端 `requiresPicker(kind)` 过滤不显示。

---

## session_paths 单一用途与 uploads 哨兵 pid

## 结论

`session_paths` 表只用于**目录授权**（抽屉列表）。上传文件路径不再写入该表。

- **抽屉哨兵 pid 全家**（aux_paths.go）：root=-2、hist=-3、uploads=-1。三处
  预览/diff 接口（serveFile、handleGetFileDiff、handleGetFileDiffStatus）曾各自
  switch 哨兵 pid，重复且易漏（root/hist 漏识别导致"路径ID=-2不存在"）。已抽
  `resolveDrawerRoot(uid, sid, pid)` helper（aux_paths.go）统一解析，所有接口
  必须经它取 rootPath，禁止各自 switch。

## 文件名约定

上传文件名 = `img_<uuid>.<ext>`（uuid 为 8-32 位 hex）。旧格式 `<sid>_img_<uuid>.<ext>`
已废弃，文件名不再含 sid（sid 越权由 sessionOwned 兜底）。

## 追踪入口

上传 → `api_upload.go:uploadAfterUpload`（移动文件到 uploads/，写审计日志，返回 {relpath}）
→ 发消息 refs → `aux_chat.go:buildUserMessage` → `resolveImagePath`。
抽屉 → `handleGetPaths`（无 pid）→ `listDrawerEntries`；钻目录 → `browsePath`。

---

## 会话历史存储（history.jsonl / history.idx）

会话目录 `users/<login>/<sid>/`：`history.jsonl`（每行一条消息完整正文）、`history.idx`（每行 `offset,role`，仅定位）、`mode.ctx`/`path.ctx`/`tree.ctx`/`prompt.ctx`（本轮注入的上下文落盘）。由 SDK `go.xrfang.cn/openai/history` 维护，读取按 idx 偏移切片 jsonl 再 Unmarshal。

## 自指放大陷阱

assistant 消息**先落盘再执行其工具调用**，工具读该文件必然读到发起调用的消息本身。整份原样返回会导致 tool result 写进历史、下轮副本翻倍（实测 prompt_tokens 10496 → 24590 → 50917）。正确姿势：`tail -n N` + 显式截断宽度；不整份回灌；不顺手 `ls` 父目录（session 目录动辄数百个）。

## idx 校验缺口与自愈

- SDK `validateIdx` 只比对行数不校验偏移 → "行数恰好相等"的坏 idx 长期存活；`Bind` 缓存未命中才校验，坏条目进缓存后不自愈。
- 坏 idx 症状：`invalid character '{' after top-level value` 或 `unexpected end of JSON input`。
- 自愈：删 idx（含 `.tmp`）→ 用**新的** history.Folder 实例重新 Bind → 行数不一致触发 rebuildIdx。只自愈一次。
- bty 落点：`serve/aux_history.go` 的 `historySession` 薄封装（Load/Range/Count 均带自愈重试一次），测试 `serve/aux_history_test.go`。

## 其他陷阱

- `history.Folder()` 每次调用 `go cache.Start()`，SDK 无 Stop → 泄漏 goroutine + 缓存；bty 封装每实例一次，泄漏面收敛但未根除。

---

## session 类型（kind）决策：取消，改为动态装配

## 决策（已定）
取消 session 类型（`sessions.kind` = chat/ask/code/task/tutor/notify），不再有"用户开 session 时选类型"这一步。
替代方向：**动态装配**——极简底座 System Prompt + 骨架（交流 / 做事）作为基础 skill + pref/skill 覆盖参数。
覆盖优先级链写死（skill 作者不可调）：平台底线 > 用户 pref > 用户显式选中的 skill > 自动挂载的 skill > 骨架默认。
意图识别供应商（sys1_providers）已从代码与 schema 中彻底移除，不再有意图识别环节。

## 空窗期断言矛盾与隐式 workdir（已修复）

删 kind 后暴露的矛盾：`requiresPicker` 随 kind 一起删除，建 session 时不再预插 `session_paths` 行。
首次 picker 时以"`session_paths` 零行"判定"从未绑过 home"，从而把 home 升级到 git root；
但发消息路径 `runChat`（`serve/aux_chat.go`）拿到零行 Home 时会触发 "session home not set" 断言失败——
零行状态在空窗期（未 picker 但已发消息）是合法的，与 picker 升级判定冲突。

修复：恢复 e027027 删除的隐式 workdir 逻辑，`runChat` 发消息前调 `ensureImplicitHome`：
无 `is_home=1` 行时惰性派生 `<workDir>/users/<login>/<sid>/workdir` 并写入 `session_paths(is_home=1)`。

关键不变量：**不能在建 session 时预插行**——空窗期零行是首次 picker 升级到 git root 的判定依据，
且 kind 已删，建会话时无法区分对话/项目容器。升级语义 = 对话容器（is_home=1 且路径为隐式 workdir）首次 picker 时换绑到 git root。

---

## 多 session 切换不变量与数据流

后端 ws conn + sink 订阅 + chunk seq 续传机制的"事实清单"，将来回归时直接对照。

## 核心不变量

- **每个 ws conn 只持有一个 sink 订阅**（`api_chat.go` `currentUnsub func()`）
  - 切 session = `currentUnsub()` 移除旧 writer + `Subscribe` 新 sink
  - 前端任意时刻只收一个 sid 的 chunk
  - **不需要保留后台 session 的 chatMessages 占位**
- **`SessionSink.seq` 单调递增，跨 emit 不重置**（在 `ClearBuffered` 时才归零）
- **bty seq ≠ SDK seq**：SDK `StreamCallback(seq int)` 的 seq 是 `folder.chunks` 切片索引，每次 emit 重置；bty 需要跨 emit 持续，**必须用自己的计数器**
- **SDK `Assemble(false)` / `ChunksSince()` 不可用**：只在 `runChat` 的 folder 实例有效；`handleGetSession` 和 WS watch 创建的是不同 folder 实例，chunks 为空
- `Chunk.Seq` 与 `HistoryMsg.Active` 用 `omitempty` —— 旧前端/旧后端兼容退化（全量回放）

## 续传协议

| 路径 | from_seq | 含义 |
|---|---|---|
| 切到正在流式的 session | `lastSeq`（来自 HTTP active 消息的 seq） | 后端只发 `seq > lastSeq` 的 chunk（通常为空） |
| 切到非生成中 session | `0` | buffer 为空，正常 |
| 新建 session | 省略/0 | 同上 |
| send 触发 `ensureSinkSub` | 始终 `0` | `WriterCount() > 0` 守卫避免重复订阅 |

## HTTP active 消息

- 仅 `handleGetSession` 的 `tail` 模式（首次加载）返回，`before` 分页**不返回**
- 条件：`IsActive(sid)` 且 `SessionSink.ActiveMsg()` ok（最后一片 `Finish==""` 时）
- 内容：`reasoning + content + model + vendor` 的简单拼接（无 think-tag 解析，前端 toMessage 处理）
- 含唯一 ID + `active=seq` 字段
- SDK `emit` defer 保证：buffer 中已完成消息（`Finish!=""`）都已写入 jsonl，所以 active 消息只是"当前正在流式"那条

## Session 完成竞态

`HTTP 返回 active=10 → 后端 Finish chunk → ClearBuffered → chat-finished meta → 前端创建 handler(lastSeq=10) → watch{from_seq:10}`，ReplaySince(10) 为空，前端永远收不到 Finish。

**处理**：chat-finished meta 到达时，若 handler 存在且 `!gotFinish`，触发 `getSessionHistory` 重载。SDK defer 已保证 jsonl 有完整消息，重载后替换 partial。

## 已知 bug

空气泡 / error 段相关设计：错误卡片链路见本文下方"错误卡片链路"节。

## 关键代码位置

- `chat/sink.go`
  - `SessionSink.seq` 计数器 + `WriteChunk` 赋值
  - `ChunkBuffer`：Append / ReplaySince / ActiveMsg / Clear（`DropLast` 全项目零调用，buffer 在整个 Emit 循环累积，ClearBuffered 在 Emit 返回后一次性清空）
  - `fanout` 只对订阅 sink 的 writers 投递
- `api_chat.go`
  - 单 ws conn 单 sink 订阅：`var currentUnsub func()`
  - `case "watch"` 解析 `data.from_seq`，用 `ReplaySince` 替代 `ReplayAll`
  - `ensureSinkSub` send 路径始终 `ReplaySince(0)`
- `api_sessions.go`
  - `historyMsg.Active`
  - `handleGetSession` tail 模式追加 active 消息
  - `IsActive`
- `aux_chat.go`
  - `SetStreamCallback`（签名需适配 SDK v0.50+：`func(_ int, cc *openai.ChunkChoice) error`）
  - `ClearBuffered` 调用
- SDK emit 落盘：`client.go`（defer 写 outputs + Assemble 兜底 + 急切写 inputs）

---

## LLM 插嘴 queue 双消费点机制

## 概述

bty 的"LLM 输出中用户插嘴"采用 queue 语义：输出中发送的消息进后端 pending 队列，不中断当前生成。两个消费点：

- **消费点 1（工具轮注入）**：SDK `MessageInjector` 在工具结果后注入，插嘴与工具结果同一轮发给 LLM。后端在 injector 消费后发 `interrupt-consumed` meta。
- **消费点 2（stop 场景）**：runChat 结束 defer 里 DrainPending，非空则启动新一轮 runChat，插嘴作为新 ask 落盘；新一轮起步发 `session-active` meta。

## 关键代码位置

- pending 队列：`aux_sessions.go`（`EnqueuePending` / `DrainPending`，全局 map + mutex）
- send 分支：`api_chat.go` case "send"（`IsActive(sid)` → EnqueuePending，否则 `go runChat`）
- 消费点 1：`aux_chat.go` runChat 内 `client.SetMessageInjector`（SDK v0.53.0+）
- 消费点 2：`aux_chat.go` runChat 的 defer（注册于 chat-finished defer 之后、Unregister 之前——执行顺序 act.Catch → chat-finished → 新一轮 → Unregister）
- 前端缓存层：`use-chat-stream.ts` `pendingInterrupts` state + `migrateInterrupts` / `createAssistantBubble`
- 前端 UI：`composer.tsx` 输入框上方叠加层
- 取消插嘴：前端 `removePendingInterrupt`（use-chat-stream.ts）→ ws `cancel-interrupt` → 后端 `RemovePending(sid, id)`（aux_sessions.go）

## 容易踩的坑

1. **Unregister 必须条件删除**：`Register` 返回自增序号，`Unregister(sid, id)` 仅当 `cancels[sid].id == id` 才删。否则旧一轮 defer Unregister 会误删新一轮注册的 cancel（插嘴结束旧轮启动新轮时必现）。注意 Go 中 func 值不能 `==` 比较，必须用序号 token。
2. **消费点 1 没有 session-active 信号**：工具轮注入后仍是同一 runChat，前端需要 `interrupt-consumed` meta 才能把缓存层插嘴迁移到正确位置（最后一条 user 之后，LLM 回复之前）。若只等 session-active，消费点 1 的插嘴永远留在缓存层。
3. **迁移模式区分**：消费点 1 用 `after-last-user`（插入最后一条 user 后），消费点 2 用 `append`（尾部）。两者不能统一成 append——消费点 1 的插嘴顺序上在 LLM 回复之前。
4. **取消插嘴的 id 贯通**：前端 `PendingInterrupt.id`（`i-...`）必须随 `send` 带给后端（`SendInput.ID` → `pendingMsg.id`），否则 `cancel-interrupt` 无法按 id 定位。删除与 DrainPending 并发由 `pendingMu` 保证线性化；消息已被消费时 RemovePending no-op，前端缓存层条目也已迁移消失，不会误删。

## 相关文件

- SDK 注入点：`go.xrfang.cn/openai` client.go `Emit` 外层循环 `wg.Wait()` 后
---

## LLM 就绪遮罩（"尚未配置 LLM"）链路排查入口
## 陷阱：READY_STEPS 的 tab 名与 settings 页耦合

- `READY_STEPS` 里的 `tab` 直接拼进 `/settings?tab=<id>`。
- `frontend/pages/agent/settings/component.tsx` 的 `ALL_TABS`（由 `TAB_GROUPS` 摊平）是白名单：**不在白名单里的 tab 值静默回落到 `account`**，不报错。所以 tab 改名/删 tab 时不会编译报错，只会把用户丢到"账户"页。
- 历史：`roles`（"模型选择"）tab 已删除，`READY_STEPS[1].tab='roles'` 曾是悬空值，会把用户静默丢回 account 页。

## 诊断顺序

1. 遮罩是否显示 → 只有 `status != 0` 才显示；不显示说明 `vendors`/`models` 有 active 行。
2. 遮罩按钮打不开服务配置页 → 检查 `READY_STEPS[0].tab` 是否仍在 `TAB_GROUPS` 白名单内。
3. 自动标题不生效 → `SELECT task, task_type, model_id FROM system_task_models`：`title` 的 `task_type` 只有 `llm` 一种，`model_id` 为 NULL 即未配模型（不挡 chat 页）。

---

## serve 错误分类实现：SDK 错误串结构与锚定状态码

## SDK 错误串结构（go.xrfang.cn/openai）

非 2xx 时 SDK `panic(rep.Status + "\n\n" + body)`，act.Catch 捕获成 error 后：

- `err.Error()` 首行必是 HTTP 状态行（如 `529 Service Unavailable`），随后是 JSON body（可能带 stack trace）
- 落盘到 history.jsonl 的 meta 消息：`FinishReason = err.Error()` 第一行，`Content = 剩余部分`

## errCategory 分类（serve/aux_chat.go）

- 用 `parseStatusCode` 锚定首行正则 `^(\d{3})(?:\s|$)` 提取状态码，**禁止**在整串里 `strings.Contains` / regexp 扫 `5\d{2}`——stack trace 中部的 PC offset / 地址段会污染（典型：529 被误判成 500 "上游服务内部错误"）
- cancel 检查必须在状态码之前（context canceled 可能含 5xx 数字）
- 分类表：401/403→auth、429→rate_limit、500→"上游服务内部错误"、502/503→"上游服务暂时不可用"、504→"上游服务超时"、529→"上游服务繁忙"、其他≥500→server、其他 4xx→unknown
- `parseErrorBody`：先截掉 stack 段（兼容单/双换行 `\nStack trace:`）→ 若不以 `{` 开头则跳过首行状态码 → 解析 JSON 提 `error.message` / `request_id`
- msg 优先展示 JSON message（用户可读中文），失败退化为 `HTTP <code>`

## 两种 JSON 错误格式（history.jsonl 解析时区分）

- **聚合层格式（agg）**：`{"type":"error","error":{..,"http_code":"400"},"request_id":".."}`，分隔符为双换行 `\n\nStack trace:`，携带 request_id / http_code，message 为用户可读中文（如 429"已达到 Token Plan 用量上限…"）
- **上游原生格式（native，OpenAI 兼容）**：`{"error":{message,type,code,param}}`，分隔符为单换行 `\nStack trace:`，无 request_id / http_code（火山引擎 400、OpenCode 400、DeepSeek 402/401 等）
- `error.message` 两种格式均 100% 存在
- 陷阱：只按 `\n\nStack trace:` 拆会把 native 格式整体当 content，JSON 解析失败误判"NOT JSON"——必须先定位 `\nStack trace:`（含单换行）截断再解析

## 真正 NOT JSON 的错误

只有这些没有 JSON body：`max LLM rounds exceeded`、网络层错误（content 直接以 `Stack trace:` 开头，如 tcp reset / idle timeout / context canceled）、`DEBUG: toolcall empty`、output truncation。

## chatError 协议语义

- `Message` = 用户可读错误信息（不再塞原始 stack）
- `RequestID` = 仅聚合层错误才有（native 格式无）
- `Detail` = 完整原始错误（含 stack），ErrorCard 展开时展示

reload 路径（api_sessions tail）必须把 `FinishReason + Content` 拼回完整串再分类——只传首行只能得 `HTTP <code>` 兜底，拿不到用户可读 message / request_id。

---

## 错误卡片链路与 act.Wrap 破坏 errors.Is 的陷阱

## 错误卡片的三条链路

1. **实时**：runChat 失败 → `sink.writeChatError`（sink.go，writeReliable 同步推 WS "error" 事件）+ `WriteChunk(Finish:"error")`。前端 use-chat-stream case 'error' 把错误段 push 进 handler.segments，由 finish chunk 收尾。
2. **重载**：SDK 把失败以 role:"meta" 记录落盘 history.jsonl（finish_reason=错误首行，content=stack trace）。`buildHistory`（api_sessions.go）就地挂载到紧邻前一条可见 assistant 消息的 `.Error`；前端 toMessage 转 error segment 渲染 ErrorCard。
3. **cancel 特例**：设计上用户主动停止走静默路径（aux_chat.go `errors.Is(err, context.Canceled)` → Finish:"cancel"，不发卡片）；重载时 `t=="cancel" && HasPending(sid)` 跳过（有插嘴排队=用户想继续，不发卡）。

## 陷阱：act.Wrap 杀死 errors.Is

openai SDK 的 emit 末尾 `err = act.Wrap(err)`（client.go），act.Error 只有 Error/Raw/Trace 方法、**无 Unwrap**，因此 bty 里 `errors.Is(err, context.Canceled)` 永远 false，cancel 静默路径是死代码。后果：用户点停止也走通用错误路径 → 发 cancel 错误卡 + Finish:"error" + session finished reason=error（unread=1 粉色）。修法：先 errCategory 分类，或解包 act.Error（`.Raw()`）后再 errors.Is；根治可在 act 库加 `Unwrap() error { return e.Raw() }`。

## 排查工具

- 会话聊天日志：`<workDir>/logs/chat`（chatlog；关键字 runChat start / cancel hit / chat error / session finished reason）。
- history.jsonl 与 history.idx 行数必须 1:1（idx 每行 "offset,role"），meta 记录 role 记为 meta。
- 验证 buildHistory 可写 serve 包内临时 test，用 history.Folder(workDir).Bind("users", login, sid, "history") + Range(-N,0)。
- 注意：重建二进制 ≠ 重启 serve 进程；排查"代码明明正确但不生效"时先确认运行中的进程版本。

---

## config 表配置行的可见性与专用管理界面

## 可见性机制

- 工具配置页（keys-tab）= `/api/config-keys` GET，列出 config 表所有 `usage != ''` 的行。
- **config 行 usage 为空则既不出现在工具配置列表，也不可经通用 config-keys API 读写**
  （GET 查不到，POST 返回 404「不存在或不可编辑」）。usage 为空 = 内部行 / 由专用界面维护。
- redacted=1 的行，GET 返回脱敏预览，POST 传空 val = 不修改（保留原值）。

## 有专用管理界面的配置键（usage 必须留空）

- `chat.prompt`（聊天底座提示词）：服务配置 → 系统提示词（prompt-tab）。
  走专用 API `/api/chat-prompt`（GET/POST，serve/chat_prompt.go），自动保存。
  存量库需一次性 `UPDATE config SET usage='' WHERE key='chat.prompt'`（部署机执行）。
- `chat.params`（聊天参数，原 skeleton.defaults）：服务配置 → 聊天参数（chat-params-tab），
  走专用 API `/api/chat-params`（GET/POST，serve/chat_params.go），默认值 temperature=0.5,
  max_tokens=4096, max_rounds=100, reasoning=low。存量库需一次性改名 key 并清 usage（部署机执行）。
---

## 已知缺口：导入会清空正文

scanSkillDirs 只返回 name/description/conflict，**不返回 body**；而 saveSkill 总是整体重写 SKILL.md。因此「导入」一个已存在 SKILL.md 的目录时，正文会被空串覆盖（frontmatter 保留）。后端缺「仅建索引」接口或 scan 带 body。若要做非破坏性导入，需后端增强（此为后端决策，不在前端范围）。

## serve 运行日志落点与现场排查

## 落点

yal 日志（`serve/config.go`：`yal.NewLogger(yal.WithBaseName(...))`）默认写在数据根目录的 `logs/` 下：

- `logs/chat` —— chat 域唯一 Emitter `chatlog`，以及经 `act.SetLogWriter` 转发的 chat 包事件
- `logs/log` —— 主日志
- `logs/upload` —— 上传审计（只记元数据）

数据根目录以本机为例是 `~/.local/share/botany`（跨机部署时随 userdata 根走），不是一个可假设的固定路径。

## 排查手法

- 日志是**追加**的单个文件（滚动时压缩成 `chat.<时间戳>.gz`），所以"进程何时起的"可以直接搜 `server started`，取最后一条时间戳，即可判断当前进程是否加载了新构建的二进制。
- 每条记录带 `sid`，可按会话过滤出该会话的 `runChat start` / `stream start` / `stream finish` / `tool start` / `tool done` 序列；vendor 侧报错会以 `err: <非 nil>` 出现，正常运行是 `err: <nil>`。
- 启动时可能出现成片的 `gc_error: rename ... no such file or directory` —— 是归档清理遇到已不存在的会话目录，与业务无关，不必追。

---

## internal/version.go 是 Makefile 生成文件 + 构建验收标准

## internal/version.go 禁止手改

Makefile 每次构建都会执行：

```bash
cp internal/verinfo.tpl internal/version.go
sed -i 's/{VERSION}/.../' internal/version.go
```

即用 `internal/verinfo.tpl` **整体覆盖** `internal/version.go`，手写进该文件的任何函数都会在构建时被冲掉（曾导致编译失败误判为"已修复"）。

规则：
- 版本哨兵/版本字符串相关内容只改 `internal/verinfo.tpl`
- internal 包新增函数（如 ScanVersion、VersionRank）放独立文件，如 `internal/version_scan.go`

## 构建验收标准

- `go build` 仅可用于开发过程中的快速自测
- **验收标准必须是 `make build` 成功**（含前端构建、版本注入、x86_64 + arm64 交叉编译）
- 任何"编译通过"的结论，若未跑过 `make build`，不得当作验收依据

---

## wsConn 写并发不变量

serve/aux_conns.go 中 wsConn 的所有 websocket 写操作必须共享同一把写锁（sync.Mutex）：

- `wc.send`（控制帧、session-meta 等）与 `wsWriter.WriteMessage`（chunk fanout）都走 `wc.writeMu`。
- gorilla/websocket 不支持并发写，无锁并发写会导致帧丢失/损坏，客户端静默收不到数据且不触发重连（症状：发消息无流式输出）。
- ping goroutine 的 `Ping()` 是阻塞等 pong 的，**不可持写锁**，否则 pong 延迟会卡死所有写。
- 修复原则：只加锁串行化，不改消息协议与订阅语义。
