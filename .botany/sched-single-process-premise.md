# 定时任务调度：单进程部署前提（跨进程并发是有意不防的）

用户在裁定「自愈路径不做认领」时给出的前提：**同一份数据目录只可能有一个 serve 进程在读**。因此调度器的并发保护有意止步于「单进程内」，不为多实例预留机制。

## 现状（哪些防、哪些不防）

- 触发侧有原子认领：`serve/sched_engine.go` `schedClaimExec` → `UPDATE ... WHERE id=? AND status='pending'`，`RowsAffected()==1` 才算拿到。
- 自愈侧**没有任何认领**：`serve/sched_engine.go` 扫 `status='running'` → `schedRecoverExec` → `schedPushTurn` → `go schedResumeTurn`。判据只是「会话/记录多久没心跳」。
- 同进程内唯一的互斥是**进程内存态**：`IsActive(sid)` / `Cancel(sid)` / `schedAwaitIdle`——跨进程完全无效。
- 启动流程无单实例锁 / 领导者选举（`serve/cmd_serve.go`）。

## 推论（别据此写新代码，除非前提先变）

- 两个进程共享同一库时，「某条记录卡住该救」的时刻恰好是两条进程同时动手的时刻 ⇒ 同一会话被两个恢复回合并发写历史（通知重复、结果色后写盖前写、上下文错乱）。既然前提禁止多进程，不加 `exec.updated` 条件更新式的自愈认领。
- 若将来真要引入多实例，三处必须同时动：自愈认领、把 `IsActive` 换成跨进程可见的活跃标记、`docs/scheduled-tasks/design.md` 那句「将来多实例部署也不会重复跑」的措辞（它对自愈侧不成立）。

## 别踩的坑

同一轮扫描里 `schedFireDue()` 后面紧跟 `schedRecover()` 造成的「刚认领就被自愈接管」已经修过（`serve/sched_engine.go` 建会话即回写 + 无会话时按 `schedExecIdleSince` 宽限 + `serve/sched_engine_test.go` `TestSchedRecoverWaitsClaimWindow`）。讨论「同 tick 双推」时别照旧版本的说法讲。
