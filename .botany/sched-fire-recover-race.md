# 定时任务调度：fire 与 recover 在同一轮扫描里的抢跑

`serve/sched_engine.go` 的一轮扫描是 `schedFireDue()` 紧接着 `schedRecover()`，fire 把执行记录
`pending→running` 后是 **`go schedRun(...)`**（异步），所以 recover 很可能在 schedRun 还没把
`task_id/session_id` 写回时就扫到这条 running 记录。

## 症状

一条 running 记录、`session_id` 仍为空时，旧实现直接判定「进程重启、现场已丢」→ 立刻
`schedPushTurn` 起接管回合，于是**一次触发跑了两遍**：两个会话、两条通知、两次结果色写入。
端到端手测里表现为：先出现一条 `[sched-recover] ...（第 1 次）` 的回合（且 sid 与真正执行会话不同），
紧接着才是正常首轮回合。

## 修法（已落地）

1. `schedRun`：`schedEnsureSession` 一成功就 `schedMarkExec`（task_id/session_id 立刻落库），
   再做 `schedPickModel` 与跑回合——把「记录里还没有会话」的窗口压到最短。
2. `schedRecoverExec` 的 `sid == ""` 分支加初始化宽限：用**执行记录自身的 `updated`** 做心跳锚点
   （`schedExecIdleSince`，`schedule_exec` 有 AFTER UPDATE 触发器，每次回写都会刷新），
   `idle <= schedTimeout(def)` 就本轮不动；超过阈值才起接管回合。
   —— 现场真丢了（重启）时 `exec.updated` 是旧的，仍会立刻接管；只是刚认领的不会被误判。

## 判定口径（配套）

- 有 `session_id`：卡死看 `sessions.updated`（runChat 每轮成功刷新），阈值 `timeout_minutes`（自愈后翻倍）。
- 无 `session_id`：卡死看 `schedule_exec.updated`，阈值同上。
- 但「是否结束」始终只看 task 是否终态（done/abandoned）。

测试：`serve/sched_engine_test.go` 的 `TestSchedRecoverWaitsClaimWindow`（刚认领不推回合、
认领超阈值才接管）。造「很久以前认领」的记录时用 INSERT 带 `updated` 参数——`schedule_exec`
的 updated 触发器只挂 AFTER UPDATE，INSERT 不触发，比事后 UPDATE 干净（事后 UPDATE 会被触发器刷回当前时间）。
