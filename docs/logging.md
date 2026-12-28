# Logging 规则

botany 运行时产生两个日志文件，位于固定目录 `workdir/logs/`（**路径不允许配置**）：

- `chat`：业务事件流（`serve/config.go` 的 `chatlog` + `onSinkEvent` 回调），yal baseName=`chat`
- `upload`：上传/删除审计日志（`serve/config.go` 的 `uploadlog`），yal baseName=`upload`，只记元数据（sid / login / name / size / md5），不写内容

split / keep / debug / trace 通过 config 表（`log.split` / `log.keep` / `log.debug` / `log.trace`）调整，**下一次启动生效**。

---

## 事件清单（chat 日志）

所有事件都在 `logs/chat` 一个文件里，按发生时间排序；同 session 的事件用 `sid` 字段串起来。

| 事件 | 字段 | 触发时机 |
|---|---|---|
| `watch` | `sid` | session 校验/新建成功后（sid 已确定） |
| `watch replay` | `sid`, `msgs` | watch 时回放未落盘 chunk 的数量（仅当 msgs>0） |
| `send` | `sid`, `content_len` | 客户端发送一条消息 |
| `send auto-watch replay` | `sid`, `msgs` | send 时若 sid 未 watch 自动补 replay |
| `send decode fail` | `sid` | send 消息解码失败 |
| `cancel` | `sid`, `hit` | 客户端点击取消；`hit=true` 表示命中在跑的 chat |
| `cancel-interrupt decode fail` | `sid` | cancel-interrupt 消息解码失败 |
| `interrupt queued` | `sid` | LLM 输出中接话入队 |
| `interrupt cancelled` | `sid`, `id` | 取消排队中的接话 |
| `interrupt build fail` | `sid`, `err` | 接话消息构造失败 |
| `runChat start` | `sid`, `uid`, `content_len` | runChat 函数入口 |
| `step vendor` | `sid`, `model`, `dur_ms` | 解析 active vendor/model 耗时 |
| `step client` | `sid`, `dur_ms` | openai.New 耗时 |
| `step tools` | `sid`, `dur_ms` | 构造工具集（含 Chrome 启停）耗时 |
| `stream start` / `stream finish` | `sid` | 流式请求开始/结束（来自 openai 包） |
| `emit start` / `emit done` | `sid`, `dur_ms` | emit 边界 |
| `length retry` | `sid`, `id` | max_tokens 截断重试 |
| `tool start` | `sid`, `name`, `args_len` | 工具调用开始（ToolCall.Stage=before） |
| `tool done` | `sid`, `name`, `result_len`, `err` | 工具调用完成（ToolCall.Stage=after） |
| `chat error` | `sid`, `type`, `title`, `message` | sink.WriteError / sink.EmitMeta 异常时记 |
| `session finished` | `sid`, `uid`, `reason`, `model`, `duration_ms` | runChat 函数退出时统一记一次 |
| `session unread update failed` | `sid` | 写入 unread 标记失败 |
| `session paths loaded` | `sid`, `count` | 加载 session_paths |
| `sink drop` | `sid`, `reason`, `type` | ws 投递队列满丢弃 |
| `title generated` | `sid`, `model` | 异步标题生成成功 |
| `title client fail` / `title generate fail` / `title model unavailable` / `title update fail` | `sid`, `err` | 标题生成各失败路径 |
| `usage` | `sid`, `prompt`, `cached`, `completion`, `reasoning` | token 用量落库（`token_usage` 表） |
| `pack` / `pack_error` | `sid` | session 历史 jsonl 归档 |
| `gc_move` / `gc_skip` / `gc_error` | `sid` | session GC 归档 / 跳过 / 失败 |
| `task_gc` / `task_gc_*` | `home` | 完成态 task 24 小时回收 |
| `gwcli: connected` / `gwcli: disconnected` / `gwcli: dialDataPort ...` / `gwcli: not configured, skip` |  | agent ↔ gateway 客户端连接生命周期 |
| `server started` | `port`, `workdir` | serve 启动 |
| `session_active`（meta，不入 chatlog） | — | 推送给前端的 ws meta 事件 |

**`reason` 取值**：

| 值 | 含义 |
|---|---|
| `stop` | OpenAI 自然结束 |
| `length` | 触发 max_tokens |
| `tool_calls` | 模型返回了工具调用 |
| `cancel` | 用户点了 cancel，或 session.Cancel 触发 context cancel |
| `error` | 模型调用 / 流处理 / panic 兜底 |

---

## 速查表

| 我想找…… | 看哪里 |
|---|---|
| 某次 chat 请求跑了多久、为什么结束 | grep `sid=<id>` → 看 `session finished` 的 `reason` / `duration_ms` |
| 某次 chat 卡在哪一步 | grep `sid=<id>` → 看 `step vendor` / `step client` / `step tools` 的 `dur_ms` |
| 某次 chat 调了哪些工具、参数多大、结果多大 | grep `sid=<id>` → 看 `tool start` / `tool done` |
| 用户在某个 session 上的操作序列 | grep `sid=<id>` → 按时间顺序读 `watch` / `send` / `cancel` |
| cancel 是否真的生效 | grep `sid=<id>` → 看 `cancel` 的 `hit` 字段 |
| 某个 session 出过什么错 | grep `sid=<id>` → 看 `chat error` |

---

## 配置项

| 配置项 | 含义 | 默认 |
|---|---|---|
| `log.split` | 单文件大小阈值（字节） | `10485760`（10 MiB） |
| `log.keep` | 保留的轮转历史份数 | `3` |
| `log.debug` | 是否启用 debug 日志 | `0` |
| `log.trace` | 调用栈追踪级别 | `0` |

修改方式（`config` 表）：

```sql
UPDATE config SET val='1' WHERE key='log.debug';   -- 打开 debug
UPDATE config SET val='1' WHERE key='log.trace';   -- 打开 trace
```

生效时机：**下一次启动**。当前进程不退就不重读 `log.*` 系列。