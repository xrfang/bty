# task 包：步骤树聚合器与文档机制陷阱

---

## task 包与步骤树的聚合器陷阱

- task_* 工具集在 `task/` 包：store.go（存储+树算法）、tools.go（5 工具）、render.go（markdown）、sync_key.go（git remote 派生归属键）。
- serve 侧：`tasksStore *task.Store`（aux_tasks_db.go 初始化），setupToolbox 无条件挂载 `task.Tools(tasksStore)`。
- **陷阱**：父步骤是状态聚合器，其 status=1 是派生值。查找"执行中步骤"时必须只匹配**叶子**节点（`runningStep` 只认 leaf），否则深度优先会先命中父步骤，把汇报错误地写到父上，且症状诡异（写入丢失/状态回跳），不易从测试输出直接看出。
- 工具参数 struct 必须加 json tag：`task_id` 与 `TaskID` 在 encoding/json 大小写不敏感匹配下不相等（下划线差异），漏 tag 会静默得到零值。
- dbop 事务模式：`tx, done := dbop.Begin(db); defer done(nil)`；dbop 错误走 panic，由 tool.Exec 的 act.Catch 兜底成 Go error；领域错误按契约返回 `{"ok":false,"error":...}` JSON。
- **不变量**：`task_next_step` 的汇报模式与定位模式（`locateCurrent`）必须同语义自愈。`task_plan` 允许向 running 父步骤追加子步骤，父随即变非叶聚合器、其 status=1 不再是执行单元，此时 `runningStep` 返回 nil：两种模式都要 fallback `firstPendingLeaf` 并把该叶子置 running（+`deriveParents`），否则汇报模式报"没有执行中的步骤"卡死，而定位模式因同样 fallback 却能继续——同一状态两种行为分叉，症状难查。

---

## task_plan 的 planning/running 双语义

- planning 期 task_plan 重写：该层未执行（0）步骤连同子树物理 DELETE（node.each 前序遍历收集 id，IN 批删），position 重新从头排（maxPos 排除被删步骤后重算）。
- running 期保持旧行为：UPDATE 标 4 废弃，保留记录（progress 的 total 口径依赖废弃记录存在）。
- 响应字段 discarded 统一表示被清掉的步骤数（两种模式下都是数量语义）。
- 陷阱：改 WHERE 条件时曾丢失 `AND status=?` 导致运行中步骤也被标废弃（runningStep 找不到执行中步骤，task_next_step 报"没有执行中的步骤"）。
- 相关代码：task/tools.go taskPlan / anySlice；task/store.go node.each / runningStep / progress。

---

## task_docs 附加文档机制

- DDL 在 `assets/schema/tasks/task_docs.sql`，`Store.Open` 自动重放（幂等）。
- task_docs 无外键：`PurgeExpired`（store.go）先手动 DELETE task_docs 再删 tasks。
- `updated` 触发器（update_task_docs_updated / update_tasks_updated）会把任何 UPDATE 的 updated 拨回 now —— 测试里无法把 updated 拨回过去做 TTL 过期测试，只能用 PurgeExpired(0) 并 sleep >1s（datetime 精度为秒）。
- 工具链：task_doc（只写：新建/整体覆盖，64KB 上限，终态禁写）；读回正文唯一通道是 task_get 带 doc_id。
- 读 API：Detail 返回 (task, steps, docs)；单篇正文走 `/api/tasks/{task_id}/docs/{doc_id}`（serve/api_task_detail.go）。
- 前端：TaskDocsSection（task-detail-tab.tsx）按需拉取正文并缓存；docs 为空整区不渲染；mock-b2 视觉基准不在仓库内。
- 教训：本文件编辑器（fs_line_edit）在大段插入时极易产生重复/残缺行，复杂改动应整体 fs_write 重写；本次 tools.go/api.go/tools_test.tsx 均返工多次。

---

## 任务详情页文档式排版

- 详情 tab 渲染在 `frontend/pages/agent/chat/task-detail-tab.tsx`，视觉基准是会话中提供的 mock HTML（mock-b2，不在仓库内）。
- markdown 渲染统一复用 `frontend/components/Markdown.tsx`（`.markdown` class 作用域，react-markdown + GFM/KaTeX + react-syntax-highlighter，主题感知）。
- `frontend/pages/agent/chat/TaskStepTree.tsx` 是侧边栏 menu 专用组件（紧凑折叠样式）；detail 模式死代码已于排版改写后清理。
- 约定：详情页状态强调 running 红 / done 绿，其余中性；子步骤用 ◦ 前缀 + border-l 引导线缩进，不显示序号。


---

## task_next_step 是 planning→running 的唯一入口

- `task_plan` 只写/改步骤树，**不改任务状态**；任务从 planning 到 running、步骤从 0 到 1（执行中）只发生在 `task_next_step`（`locateCurrent`）内部。
- 因此"写了计划就直接动代码"的实际后果：task 恒为 planning、所有步骤恒为未执行，整个执行期没有任何步骤边界。收官时补调一次 `task_next_step(prev_status=2)` 只是事后追认——步骤清单一次性全部成功、无失败记录、无逐步骤结果，历史完全失真。
- 正确节奏：计划写完（或接手已有计划）后**第一件事**无参 `task_next_step` 开工；每完成一步立即 `task_next_step(prev_status=2, prev_result=...)`；失败用 `prev_status=3`。步骤边界即汇报边界，不能攒到最后。
- 判定违规的客观依据：会话历史里**首个文件写操作早于首次 `task_next_step`** 即已绕过（可按时间序比对历史消息中的首个写工具调用与首次 task_next_step 的先后）。
- 同类易混点：`task_update(status=done)` 要求所有步骤已执行完，故绕过路径只有在补调 `task_next_step` 之后才能收官，这正是"收官才补调"的成因。
