# 通知中心的用途边界与通知机制分工

通知中心（铃铛下拉 + banner，后端收件箱 + /ws/notify）只有两个既定用途：

1. 升级成功后的提示（aux_skills.go 经 PublishNotification）；
2. 定时任务执行会话中 LLM 调用 send_notification 工具发送结果通知（sched_session 提示词明确要求）。

分工要点：

- **会话结束时的用户提醒**走浏览器 Notification API（use-tab-notification.ts，浏览器失焦时触发），与通知中心无关，与 task 也无关。
- agent（LLM）在普通会话中**可以**主动调 send_notification（工具对所有会话注册，serve/agent.go），这是合法用途——判断标准是"是不是 harness 无条件发的"，LLM 主动发不违规。
- harness 层没有任何 task 终态自动发通知的代码（notifyResult/PublishNotification 调用方仅限定时任务引擎失败告警、skill 重建告警、send_notification 工具）。

踩过的坑：曾把"LLM 在 task 收尾发了通知中心通知"误判为机制违规，立项要清理/收窄工具，实际无需任何改动。遇到通知相关疑问先对照上面的用途边界。
