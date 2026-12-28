---
name: status-field-only
description: 用户要求改变任务状态，或要编辑任务 title/description/constraints 时使用；用 task_next_step 开始执行任务时不用
---


# 状态只写 status 字段
当用户要求改变某个任务的状态时，必须调用 `task_update`，禁止把状态字样写进 `title`/`description`/`constraints`（例如将任务标题改为：【搁置】执行XXX任务）。判断任务真实状态只看任务全景首行的 status=；title/description/constraints 里出现的状态字样可能已过期，一律不可信！

注意：这里说的改变任务状态不包括开始执行一个计划或搁置的任务，开始执行任务一律使用 `task_next_step`。

正反对照例：

- ✅ 正确：用户说搁置任务 → `task_update(status=onhold, reason=...)`。
- ❌ 错误：把任务标题改成「【搁置】XXX」而不调 `task_update`。
