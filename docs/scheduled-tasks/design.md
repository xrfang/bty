# 定时任务调度引擎设计（once 先行）

> 状态：设计定稿（2025 讨论），开放项见文末。
> 范围：第一步只实现 `once` 类型，全链路跑通；daily/weekly/monthly 后续只改"生成下一条 exec"的逻辑，执行链路零改动。
> 更新：四种周期类型（hourly/daily/weekly/monthly）已按 §11 落地，执行链路与 once 完全一致。

## 1. 目标与总体架构

- 已有：`serve/api_scheduled_tasks.go` 完整 CRUD（prompt、vendor/model、timeout_minutes、repeat_type、once_at 等），schema 已落库。
- 缺：触发引擎（调度器）。本设计补齐。
- 执行模式：**轻执行 + task 管线**。用户保存定时任务时即在 task 系统立项；到点后调度器开新会话，由 LLM 按现有 task 管线执行该 task。
- 设计原则：**调度器是簿记员，不是法官**——调度器只维护状态机与时间判定，不做任何业务语义判断（尤其不判失败）。

## 2. 调度器

- 形态：随 serve 启动的常驻 goroutine，全生命周期管理；优雅退出随 serve 关停。
- 周期：每 30 秒扫描一次 `schedule_exec` 表；调度最小精度 1 分钟（扫描周期 < 精度一半，不漏不重）。
- 状态全在 DB：进程重启后扫描循环自然补触发，无内存定时器丢失问题。
- 认领（防重复执行）：捞到到期实例后执行
  `UPDATE schedule_exec SET status='running', started_at=? WHERE id=? AND status='pending'`，
  受影响行数 = 1 才启动执行 goroutine。将来多实例部署也不会重复跑。
- 每轮扫描 = 到期认领（`schedFireDue`）+ **兜底排期**（`schedEnsureNext`）+ 超时自愈（`schedRecover`）；周期类型的排期口径见 §11。
- 并发上限：**暂不做**。上游限流概率低，出现问题时再加。

## 3. schedule_exec 表（定义/实例分离）

- `scheduled_tasks` = 定义表（已有）：描述"该做什么、何时做"，永远不变"已执行"。
- `schedule_exec` = 实例/调度簿记表（新建）：
  - `task_id`（定义外键）、`planned_at`（计划触发时间，UTC）、
    `status`（pending → running → done/failed）、
    `started_at`、`finished_at`、`exec_task_id`（生成的 bty task ID）、错误信息。
- **预生成下一条**模式：每个定义任意时刻最多一条 `pending` 记录（下一次触发）。到期实例认领成功时立即预生成下一条 pending；once 无下一次，自然终止。已执行行保留作历史。
- 扫描 SQL：`WHERE status='pending' AND planned_at <= now`。

> **落地修正**（以 `assets/schema/serve/scheduled_tasks.sql` / `schedule_exec.sql` 为准，本节其余为早期讨论稿）：实际列为 `schedule_id`（定义外键）/ `scheduled_at`（计划时刻，UTC）/ `task_id`（本次运行的 bty task）/ `session_id` / `status`（仅 `pending`/`running`/`done` 三态，CHECK 约束）；**没有** `started_at`、`finished_at`、`failed` 状态与错误信息列——一次运行是否结束看成败与结果色一律看 `task_id` 指向的 task，是否卡死看 `sessions.updated`。认领 SQL 只置 `status='running'`（`WHERE id=? AND status='pending'`）。周期排期口径见 §11。

## 4. task 对象组织（包装的核心）

- **保存时立项**：用户保存定时任务时即创建 bty task，停在 planning，description 注明"等待调度，计划执行时间 xxx"。
- **触发时执行**：到点后开新会话，steps 留空，由执行会话的 agent 按现有管线自规划（`task_plan`）。系统**不做**预规划——预生成 steps 与 agent 管线必然漂移，且多一次 LLM 调用增加失败点。
- 系统侧包装 = 把约束写进 description/constraints（constraints 为代码常量 schedDefaultConstraints，触发创建任务时一次写入）：
  1. 无人值守声明：用户不在场，禁止提问/等待确认，需决策处按推荐方案直接执行；
  2. 完成义务：必须推进到终态（done/failed），不得停在 onhold/planning；
  3. 最后一步固定：发送执行结果通知（成功发结果摘要，失败发失败原因）；
  4. 输出自包含：只看通知即可明白做了什么、结果是什么。
- **来源标记**：task 记录加 sched 关联（如 sched_id 列），区分定时任务与普通任务，供列表展示与级联清理使用。
- **项目归属**：定时任务生成的 task **不绑定项目（workdir）**，且对所有用户可见——这与普通 task（项目结合）不同，需在 task 模型与列表查询中体现。

## 5. 系统提示词

- **复用基底 + 定时任务覆盖层**，不另写一套（避免与默认提示词演进漂移）。
- 覆盖层内容即第 4 节的四条约束，集中在一小段可维护的代码常量（schedDefaultConstraints）中。

## 6. 失败恢复（核心原则：不轻易判失败）

- 执行中断/卡死是常态，超时只是"可疑"信号，不是结论。
- 调度器发现 exec 处于 running 且超过 `timeout_minutes` → **不判失败**，发起**恢复**：在后台延续原 session 推一把，由 LLM 检查后给出结论——继续执行、判定成功、或判定失败。
- 无论 LLM 判什么，结果经通知推给用户，**最终裁决权在人**。
- **恢复方式 = 延续老 session，不新开**：老 session 持有完整执行历史（做到哪、卡在哪），由"当事人"接着干，避免向新上下文转述现场的失真与遗漏。实现要点：
  - 前提：session 消息历史持久化，后台可不经前端直接在既有上下文上追加消息再调 LLM；
  - 悬挂 tool_call 修复：中断可能发生在 tool call 未闭合处。恢复前检查末尾消息形态——若有悬挂 tool_call，先补一条合成 tool 结果（如"执行环境已恢复，请继续"）再追加恢复指令；若正常收尾，直接追加系统侧恢复指令（"会话因中断被调度器恢复，请检查进度并继续执行"）；
  - 原设计中"把现场交给 LLM（task ID、exec 状态等）"的转述环节不再需要，只需简短恢复指令 + 中断点修复。
- 恢复动作产生的通知与正常通知共用机制，class 可用 `sched-yellow` 或单独 `sched-recovered`，让用户识别"这是调度器推一把后的结论"。

## 6.5 执行会话的可见性

- 定时任务的执行/恢复 session **不在左侧会话列表显示**（sessions 加 `origin` 列，如 `scheduled`；侧栏查询过滤 `origin=''`，后端过滤一处管住所有入口）。
- 会话数据完整保留（统一性 + debug），查看入口收敛在 **task 详情页**（展示关联执行会话/记录）——定时任务的一切以 task 为中心呈现，不加显示/隐藏开关。

## 7. 通知

- **投递范围 = 全体用户 fan-out**：直接复用 `PublishNotification`，不加投递对象设置。理由：bty 多用户仅是会话隔离，无内部安全边界；监控类任务"一人创建、全员告警"是主场景。
- **ident = 一次性 UUID**：每次执行独立消息，不互相取代。
- **红黄绿三色语义**（经 `class` 字段承载，写入提示词/规范，由任务编写者在 prompt 中指示 LLM 自选）：
  - `sched-red`：执行失败，或需立即关注的告警（服务挂了、检查不通过）；
  - `sched-yellow`：执行成功但结果含警示信息；
  - `sched-green`：正常成功（可约定"正常不发通知"以降噪）。
- `class` 为纯展示属性（见 notifications.sql 注释），前端通知中心对这三个保留值统一着色。
- **send_notification 工具（待设计，唯一新增的工具）**：参数 `head` / `body` / `class`（红黄绿三选一），内部即 `PublishNotification`（fan-out + 一次性 UUID），无新机制。通用工具，非定时任务专用；普通会话的 agent 亦可调用。
- **三色传导链**：提示词规范约定最后一步必调 `send_notification` 并自选 class → 调度器把 class 记入 `schedule_exec.result_class` 列 → 任务列表菱形图标与通知中心着色同源渲染，无额外判定逻辑。

## 8. 清理与编辑/删除联动

- task 现行策略：终态 24h 隐藏 + 7 天物理删除（pinned 豁免）——不变。
- **once schedule 清理挂在 task 删除流程**：task 被清理时，检查是否存在绑定该 task 且 `repeat_type='once'` 的 schedule，有则级联删除（不判断时间）；exec 历史行随定义级联删。
- **编辑（未触发）**：更新定义 + 重算 pending exec（删旧插新）+ 旧占位 task 物理删除、按新定义重建。
- **删除**：abandon 占位 task + 删 pending exec + 删定义（exec 历史级联删）。
- **已触发后的编辑**：只影响"下一次"；once 无下一次，前端应禁用编辑。

## 9. 时区

- `once_at` 输入按本地时区（RFC3339 或 'YYYY-MM-DD HH:MM'），存储转 UTC；扫描比较用 UTC；展示转本地。沿用项目现有时区策略（服务器时区 + 内嵌 tzdata）。

## 10. 前端呈现

- scheduled-tasks 页面表格列：**计划、下一次、上一次（结果）**；详细信息点进查 task。
- **任务列表新增定时任务类型图标：菱形**（A=方块、B=圆点、定时=菱形），颜色对齐通知三色语义：
  - 待执行（planning，等调度）：空心红菱形 ◇；
  - 执行中（running）：实心红菱形 ◆；
  - 完成（done）：实心绿菱形 ◆；
  - 完成但结果需警示：实心黄菱形 ◆（读 `schedule_exec.result_class`）。
  - 回退规则：LLM 未走到通知步骤（`result_class` 为空）→ 红色实心菱形（未发通知本身即异常信号），不引入第四种颜色。

## 11. 周期排期（hourly / daily / weekly / monthly）

四种周期类型与 once 共用同一条执行链路（保存/认领时预生成下一条 pending + 预创建 planning 占位 task → 到期认领执行 → 收尾只回写终态，不再排期），差别只在「下一次计划时刻怎么算」。本节即该口径，代码依据见 `serve/sched_engine.go` 的 `nextPlannedAt` / `schedPrefetchNext` / `schedEnsureNext` 与 `serve/api_scheduled_tasks.go` 的 `schedRescheduleOnEnable`。

- **相位锚定**：下一次 = 上一次**计划时刻**（`scheduled_at`）按规则推进到的、严格晚于当前时刻的最近命中；**不以上一次执行完成时刻为基准**。
  - daily / weekly / monthly 由 `time_of_day`（按 `time.Local` 解释）+ 星期/日期 CSV 决定，相位天然稳定（daily 09:00 永远 09:00）。
  - hourly 以「上一次计划时刻 + N 小时」为相位；若该时刻已过则从当前时刻重算链路（漂移一次，接受）。
  - hourly 首相位 = 保存/启用时刻 + N 小时，**不对齐整点**。
  - weekly 取值 1=周一 … 7=周日；monthly 选中日期当月不存在时取**当月最后一天**（向后看 `schedMonthlyLookahead = 3` 个月）。
  - 规则非法（`repeat_every` / `time_of_day` / CSV 解析失败）时返回 `零值,false`：**不猜默认值、不插永不触发的 pending**，只记 `sched_next_invalid` 警告。
- **错过不补**：pending 的 `scheduled_at` 早于当前时刻超过 `schedMissedGrace = 1 分钟` 即判「错过」——不执行，直接丢弃该 exec 及其预创建 planning 任务；1 分钟内的正常抖动照常触发（扫描周期 30s）。错过判定的处理只删不补，同一轮扫描的 `schedEnsureNext` 兜底补位。
  - once 同样适用；once 被判错过时：占位 task 置 done + `result_class='sched-yellow'` + 一条 sched-yellow 通知（class→level 映射沿用 `notifyResult`），再把定义 `enabled=0`——**杜绝静默丢任务**。
- **同定义串行**：该定义已有 `running` 执行记录时，新到期的 pending 判「跳过」——删该 exec 及其预创建 planning 任务（不引入 `skipped` 状态、不改 CHECK 约束），打日志；不在此处排下一次，下一轮 `schedEnsureNext` 兜底补位。
- **兜底排期**：每轮扫描除 `schedFireDue` + `schedRecover` 外跑 `schedEnsureNext`，保证每个 `enabled=1` 的定义始终有一条 pending；定义处于 running 且无 pending 时也补一条。pending 若因异常丢失，定义不会永久停摆。
- **停用 / 启用**：停用入口即清残留 pending（含预创建占位 task）；已认领的在跑执行不受影响，收尾不再排期。启用入口对周期定义**一律重排**（跑过一轮不算「已触发过」，历史执行记录不锁死定义），once 已触发过仍不重建。
- **失败不影响排期**：失败照常排下一条，不自动暂停定义（调度器不是法官）；失败通知按周期照发。
- **零 DDL**：`repeat_type` 的 CHECK 枚举与 `repeat_every` / `time_of_day` / `once_at` 语义沿用 `assets/schema/serve/scheduled_tasks.sql`，本节不新增列、状态值或索引；exec 历史清理沿用现有 GC（task 终态后 `gcSchedArtifacts` 按 task_id 精确删）。
- **保存后立即执行（run_immediately）**：一次性标志，不落库；仅 `repeat_type=hourly` 生效，其它规则记一条日志后落普通排期。生效时等价于直接以 `running` 插入一条 `scheduled_at=now` 的执行记录（无 pending→claim 中间态）+ 预创建 task 并回写 `task_id` + 预生成下一条 pending + 立刻起后台执行；允许同定义并发（用户勾选即明确要求）。

## 开放项

- 并发上限：暂不做（见 §2）。
- LLM 介入诊断的深化（恢复会话之外的主动诊断）：后置。
- 外部通知通道（邮件/webhook）：后置。
