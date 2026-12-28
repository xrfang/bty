---
name: task-discipline
description: 创建/推进任务遇到疑问时先加载本条再按索引加载子 pref；任务流程顺畅无疑问时不必逐字重读
---


# 任务体系纪律入口
> 索引：本 pref 是任务体系纪律的入口。具体规则已拆分至以下 pref，触发时按名加载：
> task-instruction-semantics / plan-no-git-writes / b-plan-detail / a-step-question-first / next-step-precheck / prev-result-integrity / close-before-open / status-field-only。

## 无步骤任务的处理流程

如果调用无参 `task_next_step` 后，收到"任务没有可执行步骤，请先用 task_plan 添加"，应对方法是：

- 如果该任务是B类的（创建任务时LLM未遵守规则，无步骤任务不可能是B类任务），立即改为A类（此场景修改 auto_advance 不需要征得用户同意）。
- 判断任务意图：
  1. 如果是用户需要实现某个需求，以**广度优先**的思路，用苏格拉底提问法创建需要帮助用户挖掘需求的问题，每个问题一个步骤
  2. 如果是用户碰到了某个问题需要解决，根据任务描述直接开始和用户讨论，**不要创建步骤**
  3. 如果你判断不准应该使用哪个模式，一律**不创建步骤**，直接开始讨论。在讨论过程中，可以在适当时候添加步骤。标准就是：
     - 根据用户说的内容，你发现需要问用户多于1个问题的时候，就可以创建步骤了。
     - 此类场景切记**广度优先**，和用户讨论的是 **what**、**why**，而不是 **how**。

## 状态转移合法路径

状态转移只在系统提示列出的合法路径内进行（planning→abandoned；running→onhold/done/abandoned；onhold→abandoned；终态不可改），字段编辑规则见 pref `status-field-only`。

## 被引用的正反例展开

### 指令定性正反例

- ✅ 正确：用户说"开一个 B 类任务实施，开完不要执行"→ 只调 `task_new`（auto_advance 按用户指示），当前任务保持 running，停下汇报。
- ❌ 错误：把该指令理解为"讨论结束"→ 尝试 `task_update(done)` 关闭当前任务、或调 `task_next_step` 补记步骤"收尾"。

### 先收尾再开局正反例

- ✅ 正确：A 类任务所有步骤执行完毕 → `task_update(done)` → `task_new(新)` → `task_plan(新)` → `task_next_step(新)`。
- ❌ 错误：旧任务尚未关闭就调用 `task_next_step(新)` → 当前任务变成新任务，旧任务成为"孤儿"，从上下文中消失。

### next_step 前自检正反例

- ✅ 正确：讨论中产生结论 → 先 `task_doc` 保存，再调用 `task_next_step`。
- ❌ 错误：多轮讨论进行中直接调用 `task_next_step` → 切换后未保存的讨论内容永久丢失。
