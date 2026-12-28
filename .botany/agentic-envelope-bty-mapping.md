# agentic 三色信封 → bty 工具状态映射

agentic 的工具返回值只有三个返回通道，颜色由通道决定，不由字段表达：

- 红：工具 Go error 返回，SDK 在 text part 前注入 `"ERROR: "` 前缀，纯文本无 JSON。
- 绿：`{"ok":true, ...数据..., "warning":"可选"}`。
- 橙：`{"ok":false, "reason":"...", ...已产生的部分数据...}`。

信封里只有 `ok` 一个判别字段，没有 `status`、没有 `error`（早期 `ok/status` 双字段设计已废弃，`suspect/http_error/exec_failed` 等枚举被判定为 adhoc）。`warning` 只搭载在绿色上，不参与颜色判定。

## bty 侧消费要点（serve/tool_meta.go toolStatus）

1. `"ERROR: "` 前缀 → `failed`，errorMsg 剥前缀；红色优先于橙色。
2. `ok:false` → `warn`（橙），**不是 failed**——信封里不存在红色，红色只走 error 通道。
3. `ok:true` → `success`，带 `warning` 也是 success。
4. `warn` 不设 errorMsg：前端 ToolCallCard 用 `tool.error` 决定红边框，设了会把橙染红。前端展示口径：橙与红徽章文案均为“失败”，靠颜色/图标区分（橙=已执行但返回失败，红=未执行/通道故障）。
5. 必须用 `*bool` 解析 `ok`，区分「字段缺失」与 `ok:false`。旧版 agentic 的返回没有 `ok` 字段，若用 `bool` 会默认成 false，把全部历史结果误判为 warn。
6. 橙色不沉淀（tool_accum 的 `status != "success"` 即不沉淀），与旧 sandbox_fail 行为一致。
