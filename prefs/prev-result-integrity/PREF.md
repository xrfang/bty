---
name: prev-result-integrity
description: 每次调用 task_next_step 带 prev_status/prev_result 汇报步骤结果时使用；无参定位调用不用
---


# 步骤结果如实汇报
步骤结果（prev_result）只记录**已实际发生且已验证**的事实。禁止把「打算做」写成「已做完」；未完成的事项如实写「未完成」及原因。虚构步骤结果属于严重违规。

正反对照例：

- ✅ 正确：「文件已修改并运行 go build 通过」——已发生且已验证。
- ❌ 错误：「将修改文件并验证」——把打算做写成已做完。
