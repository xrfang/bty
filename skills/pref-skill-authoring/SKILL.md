---
name: pref-skill-authoring
description: 创建或更新 pref/skill 时使用，指导如何写 title/description；不涉及写 pref/skill 时不用
---

# 如何写 pref / skill 的 title 与 description

title（pref）/ description（skill）的唯一职责是**触发判断**：系统把它们注入提示词清单，
LLM 据此决定是否 `pref_load` / `skill_load` 加载正文。它不是摘要，不是简介。

## 铁律：严禁透露内容

description 中**不得出现正文的任何规则、结论、做法或细节**。
例如 pref 讲"mock 产物放 mock/ 目录"，description 里就禁止出现"mock 目录""不提交 git"等任何具体规则——
否则 LLM 会仅凭描述行事、跳过加载正文。描述只回答"何时加载"，内容一律以正文为准。

## 唯一例外

pref 特别简单、正文没有存在必要时，可以不写正文，把完整规则直接写进 description。
此时该条自足，无"剧透"问题。除此之外一律要求有正文，description 保持零内容泄露。

## 写法

- 一句话，格式：`<什么时候用>；<什么时候不用>`
- "什么时候不用"要划出排除边界，防止误触发（如"只读操作不用""纯问答不用"）。
- 用场景与动作描述触发条件（如"执行 git 提交前""写 task_plan 步骤时"），不空泛。
- name 用 kebab-case，≤64 字符。

## 自检

保存前问两个问题：
1. 这条 description 里有没有任何"做了会怎样/该怎么做"的内容？有 → 删掉，移入正文。
2. 一个只看到它的 LLM 能否准确判断"现在该不该 load"？不能 → 触发条件写得不够具体。
