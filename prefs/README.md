# prefs — 出厂默认 pref 内容源

本目录存放 **botany 出厂默认 pref 的源文件**。它们是随项目版本管理的静态内容；serve 运行时的 pref 存在数据库 `pref` 表中（按用户 login 隔离），本目录内容不自动装入，由 `pref_manage(action=import)` 显式导入成为普通 pref 行（admin 落全局 `login=''`，普通用户落本人区域）。

## 内容性质

这里的 pref 都是**行为纪律类**——"每一轮都必须遵守的如何行事约定"，不是参考资料（参考资料见 `../skills/`）。每个条目在 agent 的 pref 清单中占一行（name + title），title 必须把规则本体浓缩成一句话（清单是常驻上下文，title 就是纪律的常驻形态），正文由 agent 通过 `pref_load` 取回。

## 格式约定

- 一个 pref 一个子目录，目录名 = pref 名（kebab-case）
- 目录内必须有 `PREF.md`，头部为 YAML frontmatter（`name` + `title` + `description`），`name` 必须与目录名一致；`title` 是进清单的一行，必须把规则本体浓缩成一句话（清单是常驻上下文，title 就是纪律的常驻形态），`description` 与 `title` 同值；frontmatter 之后首行为 `# <简短标题>`，其余为正文
- 本目录是外部源文件，经 `pref_manage(action=import)` 导入后成为普通 pref 行：admin 导入到全局（`login=''`，对所有人可见），普通用户导入到本人区域（私有副本）

## 当前条目

| pref | 触发条件（title） |
|---|---|
| `a-step-question-first` | 写 A 类任务的 task_plan 步骤时使用：description 应以问句开头再写背景与候选；非 A 类任务计划不用 |
| `b-plan-detail` | 写 B 类任务的 task_plan 步骤时使用：步骤必须含全部执行细节（含子步骤）；A 类任务或讨论型任务不用 |
| `behavior-rules` | 每轮行为基准，任何工具调用/文件操作/用户反馈处理场景均适用：工具失败即停、用户口述"已改"须验证、意外先联想用户操作；纯问答无工具操作时可不加载 |
| `botany-maintenance` | 要写入/清理/合并 .botany 经验笔记，或判断某内容该不该记笔记时使用；仅在对话中引用笔记内容时不用 |
| `close-before-open` | 准备 task_new 开新任务、且当前存在未关闭任务时使用（换版本废弃旧任务 / A 类产出 B 类两种场景）；当前无活动任务时不用 |
| `coding-workflow` | 开始任何编码/改代码工作前使用，按六步流程执行；纯问答、文档撰写、非代码改动不用 |
| `comment-rules` | 要在代码中写注释或评审注释时使用；不涉及注释的改动不用 |
| `frontend-ui-rules` | 新增或修改前端界面（tsx）时使用；纯后端改动不用 |
| `git-discipline` | 任何涉及 git 写操作（commit/push/分支/staging）的请示、执行或授权判断时使用；只读 git 操作不用 |
| `grill-discipline` | 用户提出想法/方案/计划需要评审可行性、或进入 grill-me 问答时使用；方案已定稿进入执行时不用 |
| `next-step-precheck` | 每次调用 task_next_step 之前使用，自检未持久化结论与讨论状态；任务处于纯执行（无讨论产出）时可快速过检 |
| `plan-no-git-writes` | 写 task_plan / 任务 description / constraints / 附加文档，且内容可能涉及 git 操作时使用；纯执行 git 已授权动作时不用 |
| `prev-result-integrity` | 每次调用 task_next_step 带 prev_status/prev_result 汇报步骤结果时使用；无参定位调用不用 |
| `runtime-output-rules` | 编写或评审任何会输出给软件使用者的字符串（GUI/CLI/日志文案）时使用；纯内部日志与开发调试输出不用 |
| `status-field-only` | 用户要求改变任务状态（搁置/恢复/完成/废弃），或要编辑任务 title/description/constraints 时使用；用 task_next_step 开始执行任务时不用 |
| `task-discipline` | 任务系统入口 pref：创建/推进任务遇到疑问（无步骤任务怎么办、状态转移合法性、指令定性）时先加载本条再按索引加载子 pref；任务流程顺畅无疑问时不必逐字重读 |
| `task-instruction-semantics` | 用户说"开新任务/立项/建 B 类任务/开完不要执行"这类指令时使用，用于定性指令边界；用户明确要求关闭当前任务时不用 |
