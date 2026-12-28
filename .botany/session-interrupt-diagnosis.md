# 会话中断 / tool call interrupted 的排查路径

结论先行：history 里出现 `ERROR: tool call was interrupted, please retry` 时，绝大多数是**一轮 turn 执行中 botany 进程被重启**，与模型、工具参数无关。

## 证据链去哪找

1. `~/.local/share/botany/users/<login>/<sid>/history.jsonl`：按行 hold 完整消息；`role=assistant` 且带 `tool_calls`、其后紧跟同秒的 `role=tool` 内容 `ERROR: tool call was interrupted...` 即为悬挂调用。
2. `~/.local/share/botany/logs/chat`（yal 结构化日志，`- <时间戳>+0800: <event>` 后跟缩进 k-v）：每轮 turn 有 `stream start` / `stream finish` / `tool start` / `tool done`；**有 `tool start` 而无对应 `tool done`**，且紧接着出现 `server started` → 进程在工具执行中被重启，工具结果没落盘。
3. `~/.local/share/botany/logs/log`：yal 的 Log 通道（异常/堆栈/selfupdate）。重启若由自升级触发会有 `selfupdate: 开始安装` + `selfinstall: 重启成功`；**两者都没有也没有 panic / Received signal 堆栈 → 是外部 `systemctl --user restart botany-agent`（或 unit Restart）拉起**，不是代码崩溃，也不是自升级。
4. 该字符串出处：`go.xrfang.cn/openai/client.go` 的 `buildInterruptError`。仅在"下一条 user 消息到达、且 history 末尾是带 tool_calls 的 assistant、且末尾无 meta FinishReason"时，为客户端的每个悬挂调用补一条 error（reason 为空即走默认文案）。reason 非空时会带更具体原因（max rounds / context canceled / output truncation）。

## 注意

- 进程重启是常态（开发期频繁 `systemctl --user restart`），只有恰好落在 turn 执行中才会造成中断；中断后会话可继续，只是丢失该轮工具结果、agent 需重新调查。
- 恢复时间点最早由"下一条用户消息"触发，因此用户长时间不发言时表现为"卡住不动"。
