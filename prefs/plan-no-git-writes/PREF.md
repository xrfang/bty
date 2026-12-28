---
name: plan-no-git-writes
description: 写 task_plan / 任务 description / constraints / 附加文档，且内容可能涉及 git 操作时使用；纯执行 git 已授权动作时不用
---


# 计划禁 git 写操作
`task_plan` 的任何层级步骤都不得包含 `git commit` / `git push` / `git add` / `git stash` / 分支创建切换，也不得用「提交改动」「推送到远端」「收尾提交」「归档」等措辞变相包含（已获会话级授权的除外，见 pref `git-discipline`）。

**原因**：计划步骤会被自动推进（`auto_advance=1` 时连续执行），写进计划就等于绕过请示，而用户容易在长计划里漏看最后一步而直接放行。提交/推送只能作为当前回合的独立请示出现，用户明确同意前不得出现在计划、任务描述、约束、附加文档里。

正反对照例：

- ✅ 正确：计划最后一步是「汇报结果并请示是否提交」，等用户明确回复后再执行 git 操作。
- ❌ 错误：计划末尾写「git commit 收尾」，借 auto_advance 自动执行绕过请示。
