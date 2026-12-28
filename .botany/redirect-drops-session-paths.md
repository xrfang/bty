# 重定向（task_next_step）后授权路径与目录树丢失

现象：LLM 在工作途中调 `task_next_step`（汇报模式）后突然"忘了"授权路径，
从 `/` 开始 `find` 找项目目录，找不到就报告"源码目录不存在、我卡在环境上了"。
这不是 LLM 犯傻，是上下文被机制性截断。

## 注入通道：只有"真实 user 消息"带路径

授权路径（landlock 清单）+ 项目目录树**不在静态 system 提示词里**
（`loadStaticPrompt` 只拼 atlas 索引），唯一通道是 user 消息文本增广：
`serve/aux_chat.go` 的 `SetUserMessageAugmenter` 调 `chatCtx.Build`
（`serve/chatctx.go`），把 `<system-context>` 前缀拼到 user 文本前。
注意 `chatCtx.Build` 是**增量**语义：只有相对 `path.ctx`/`tree.ctx` 变化的部分才返回。

## 丢失链条

1. `serve/tool_accum.go` 的 `Redirect` 只重发静态提示词 + 任务段落，**不含路径**。
2. openai 客户端 `Redirect` 把首条 system 追加落盘（"压缩点"）；`emit` 里
   `procHistory` 以**最后一条 system** 为起点丢弃之前全部消息 → 此前带
   `<system-context>` 的 user 消息从请求里消失。
3. Redirect 的新输入是 **agent 角色**消息，而增广条件是 `ask[0].Role == "user"`，
   agent→user 的转换发生在增广**之后** → 重定向这一轮拿不到路径。
4. 结果：重定向后本轮只剩 [静态 system] + [任务进度 agent]，路径信息彻底不可见。

修复（openai 仓库）：`usrAug` 放宽为 user **或 agent** 均触发（agent 发送前本就转 user），
重定向驱动消息因此能携带 `<system-context>`。注意 bty `Redirect` 删除
`path.ctx`/`tree.ctx` 由此从"兜底"变成**必要条件**——不删则 Build 判定无变化，agent 消息拿不到全量 ctx。

## 已有的修复为什么不够

`Redirect` 里删除 `path.ctx` / `tree.ctx` 让 `chatCtx.Build` 基线归零，
使**下一条 user 消息**全量重注入路径与目录树。它只在"用户重定向后又说话"时生效；
而重定向发生在 agent loop 内部，重定向后 LLM 在同一轮继续跑（驱动消息是 agent 角色），
**全程没有 user 消息** → 增广永不触发。这正是踩坑的窗口。

## 为什么多数重定向没出事（歪打正着）

重定向的 agent 消息里有"涉及文件与命令（步骤间沉淀）"段，内含绝对路径，
LLM 靠它找回路径继续干活。该段来自 `toolCallAccum` 按当前任务锚点累积的目标，
为空则整段省略（`task/tools.go` progressMessage）。
锚点 `toolCallAccum.cur` 由 `task_next_step` before 阶段设置，而它每个 runChat 重置——
若一次 run 开头就调 `task_next_step`（锚点还没攒到目标），沉淀必为空，
这类重定向就是"裸重定向"，必然抓瞎。

## 为什么不能靠 find 兜底

landlock 禁止列目录祖先：`ls /home/xrfang/` → Permission denied，
`find / -maxdepth 6 -type d -name <项目名>` 也永远搜不到（父目录不可遍历），
但直接 `ls /home/xrfang/git/<proj>` 却能成功。所以 LLM 只能依赖注入的路径，猜到才能访问。

## usrAug 对重定向 agent 消息的增广（openai v0.64.0+）

- openai 客户端 v0.64.0 起，`pendingRedir` 触发的重定向驱动消息（agent 角色）在发送前会经过 `UserMessageAugmenter`，因此可携带 `<system-context>` 动态上下文；旧版仅对真正的 user 消息注入。
- bty 侧 `serve/aux_chat.go` 通过 `SetUserMessageAugmenter` 注册增广器，无需为重定向单独处理——客户端在 client.go 内统一应用。
- 注意：这也意味着重定向 agent 消息可能携带 system-context 标签，下游解析（如 ThinkTagSplitter 之外的标签处理）需考虑该情况。
