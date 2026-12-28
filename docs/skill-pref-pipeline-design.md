# pref / skill 触发管线设计（v1.1）

> 状态：**已实现**。v1.1 相对 v1.0 的变更：存储介质改为「skill = DB 索引 + FS 正文，pref = 全量入 DB」；排序键由 `score` 改为 `usage`；skill 正文取回工具定名 `skill_load`，pref 定名 `pref_load`；取消项目级 pref（由 AGENTS.md 承载，不在本设计范围）。本文描述系统当前应该是什么样。

## 0. 一句话概括

**没有意图识别模型，没有场景词典，没有标签，没有分级。** 管线只有一条：

```
skill：FS 正文（SKILL.md + 附属文件）+ DB 索引（派生缓存，可整表重建）
pref ：全量入 DB（无文件、无 frontmatter）
  → rebuild：扫 FS frontmatter → 写索引，按 usage 物化 rank
  → 注入「- name: description/title」单段清单（top-20）
  → 正文由 skill_load(name)（skill）/ pref_load(name)（pref）按需装载：正文随工具返回，kind:name 按时间序追加到会话级 pref_skill.idx；切换（task_next_step Redirect 成功）后重建 pref_skill.ctx，注入系统提示词末尾
```

系统中没有场景、意图、分级这三个概念，因此也没有「无场景时」「sys1 不可用时」「判定不出意图时」这类分支。

## 1. 条目模型

### 1.1 存放位置

| 种类 | 作用域 | 索引 | 正文 |
|---|---|---|---|
| skill | 全局（`scope=''`） | `skill` 表 | `<serve 数据目录>/skills/<name>/SKILL.md` |
| skill | 项目（`scope=<workdir>`） | `skill` 表 | `<project>/.botany/skills/<name>/SKILL.md` |
| pref | 用户级（`login`） | `pref` 表（权威） | 同表 `body` 列，**无文件** |

- `serve 数据目录` = 数据库所在目录（默认 `~/.local/share/botany`）；`<project>` = 会话 workdir（`paths.Home`）。
- **skill 的权威在 FS，DB 是派生缓存**：索引行可随时整表重建，删光不丢数据。项目级正文随 git 走。
- **pref 全量入 DB，DB 是唯一读写口**：条目短、生命周期跟用户走、无附属文件，不需要文件系统。
- **不存在项目级 pref**：团队共享的 agent 约束由 `AGENTS.md` 承载（业界约定，另行管线，不在本设计范围）。pref 只有用户级一层。

### 1.2 元数据来源

| 字段 | skill | pref |
|---|---|---|
| `name` | 目录名（frontmatter 的 name 仅冗余校验） | 创建时用户输入 |
| `description` / `title` | frontmatter `description`（**派生缓存**，rebuild 刷新） | `title` = 保存时用户输入，**非解析产物**，随每次保存更新 |
| 正文 | 同目录 `.md` 正文 | `body` 列 |
| 附属文件 | 同目录其他文件（`scripts/`、`references/`…） | 无 |
| `created`/`updated` | 文件 mtime（不用于排序） | DB 维护的 `updated`（仅诊断） |

- skill 的 `description` 是派生缓存：文件被 shell 直改后到下次 rebuild 前，清单显示旧值，**接受此最终一致**（不依赖 mtime 检测）。
- pref 无 frontmatter，`title` 就是保存时用户填的那句话。

### 1.3 不合格条目（invalid）

- **invalid 只对 skill 存在**：目录缺 `SKILL.md` 的条目根本进不了索引（`scanSkillEntries` 只收有 `SKILL.md` 的目录）；`description` 为空的条目仍入索引，但清单区只渲染 `name`（无描述行）。
- **pref 无 invalid 概念**：写入时字段校验直接拒绝，DB 中不存在「不合格的 pref」。

## 2. 作用域模型

两个层次必须分开：

- **输入池**（rebuild 时）：skill = 全局 ∪ 项目；pref = 该用户全部行。
- **生效快照**（读取时）：项目分区 = 项目自有条目 + 未被 shadow 的全局条目；**同名项目条目 shadow 全局条目**（PATH / CSS 层叠语义），被 shadow 的全局同名条目不进项目分区。

定案：

1. 全局分区 `scope=''`：全局条目全序（用于无项目上下文的会话）。
2. 项目分区 `scope=<workdir>`：项目条目段恒在全局条目段之前，段内各自按 `usage DESC, name ASC`。
3. **项目标识 = 项目 workdir 绝对路径**，与 tasks 系统的项目归属口径一致。
4. 全局集合变化 → 重建全局分区；项目集合变化 / 项目打开 → 重建该项目分区；`cleanOrphanScopes` 清除 workdir 已消失的孤儿分区。
5. pref 无作用域叠加，按 `login` 隔离。

## 3. 排序（usage + rank）

- **usage 是唯一排序数据**：用户可设置/调整（语义 = 「预支使用次数」），`skill_load` / `pref_load` 装载时在同一字段累加。无 score、无热度衰减、无阈值切换。
- **rank 是 usage 的定期物化序号**：rebuild 时按分区内全序计算唯一序号（1 起）；**新旧全序相同则不写盘**——kvcache 只在真变化时断一次。
- **读取侧只认 rank**：`ORDER BY rank, name`，`renderSkillPrefList` 合并 skill(项目分区) 与 pref(用户) 后按 rank 取 top-20。
- **排序快照是上下文无关的**：上下文敏感性由 `skill_load` / `pref_load`（agent 看清单当轮判断）与显式通道承担；不存在自动的对话内容触发召回。
- **100 条上限硬出错**：skill 按分区计（`skillQuota`）、pref 按用户计（`prefQuota`），写入侧拒绝并提示「删除或合并」；**过滤保留**（top-20），不做「有多少列多少」。
- rebuild 触发点（当前实现，**无定时器**）：会话启动（`aux_chat.go` 对 `paths.Home` 调 `rebuildSkillIndex` + `cleanOrphanScopes`）、skill 保存/删除、skill 列表 API、`listAllSkills`。usage 变化不触发 rebuild（靠下次 set 变化或会话启动时物化）。

## 4. 注入分区与预算

### 4.1 拼装顺序

```
cp.Prompt（角色/基线行为）
  → summarizeProject(paths.Home)（atlas + playbook 记忆索引段）
  → renderSkillPrefList（skill / pref 清单区，独立成段）
  → # 重要提示（MaxTokens 等）
```

- 清单区是**独立的一段**，不并入「项目记忆索引」段：全局 skill 语义上不属于项目记忆。
- `loadStaticPrompt` 在会话首次构造时落盘 `prompt.ctx`，此后优先复用 ⇒ 系统提示词天然按会话冻结，**清单改动下一个会话生效**。
- 系统提示词末尾另有一段「已装载 skill / pref 正文」区：sysAug 每回合按会话级 `pref_skill.ctx` 追加（不落 `prompt.ctx`，故不参与冻结）。`skill_load` / `pref_load` 装载时只把 `kind:name` 追加到 `pref_skill.idx`（正文随工具返回）；`task_next_step` 的 Redirect 成功后置重建标志，sysAug 在下一轮请求组装时读 idx、从权威源重新取正文覆盖写 ctx（按 kind+name 去重、保首次顺序），再读 ctx 注入。重建失败 chatlog 并在系统提示词输出显式告警，不静默降级。

### 4.2 清单区格式

```markdown
## 可用 skill / pref 清单

以下条目的正文若不在上下文中，可调用 skill_load 或 pref_load 装载：正文随工具返回（本回合立即可读），下次任务切换后进入系统提示词。

- create-pdf: 创建 pdf 文件；用户要生成或转换 PDF 时使用
- go-web-api: Go 写 Web API 一律用 hap 框架
```

- 单一渲染：skill（项目分区优先，含未 shadow 的全局条目）∪ pref 共处一段，按 rank 排序，`- name: description/title`。
- 头部的机制说明行是**必需组成**：没有它，取回工具存在但无人调用。
- 渲染是快照的纯函数：禁时间戳、禁计数、禁「本会话新增」标记；`description`/`title` 为空的条目只渲染 `name`。

### 4.3 预算口径

| 参数 | 值 | 校验位置 | 超限处置 |
|---|---|---|---|
| 常驻条数 K | **20**（skill + pref 合计） | 读取侧（取 rank 前 20） | 第 21 名起不注入，仍可按 name 直取 |
| `description` 长度 | **≤ 200 字符**（rune） | 写入侧 | 拒绝并报错，不截断 |
| `name` 长度 | **≤ 64 字符 ASCII** | 写入侧 | 同上 |
| 单分区/单用户条目总数 | **100** | 写入侧 | 同上 |

- **代码里不做 token 计数**：多供应商 tokenizer 不一致，字符数确定、可比、能在写入侧校验。token 只作设计估算（单条典型 ~50、最坏 ~210；K=20 典型 ~1k、最坏 ~4.2k）。
- **不设动态总预算闸**：会让注入条数随描述长短抖动，用户无法解释。

## 5. pref 与 skill 的差异

**披露语义完全同构**：常驻只有 `name: description/title`，正文一律不加载，一律由 `skill_load` / `pref_load` 按需取。

| | 常驻段职责 | 正文职责 |
|---|---|---|
| skill | 判「要不要看它」（条件触发） | SOP 步骤、脚本模板、排除条件 |
| pref | **必须自足到「不展开也能遵守」**（触发条件 = 总是） | 解释性知识 |

- 已知风险（用户明确接受）：pref 常驻只有一行时，agent 可能不调用 `pref_load` 直接动手，导致偏好静默失效。吸收方式：①清单区统一机制说明行；②`title` 必须写成能触发 `pref_load` 的句子（`… Use when …`），不能只写祈使短句。

## 6. 正文取回工具契约

**skill 用 `skill_load(name)`，pref 用 `pref_load(name)`，两个独立工具。**

- 拆成两个而非合并成一个带 `kind` 的工具：两者的取回目标不同（skill 读 FS 正文、pref 读 DB 行），描述字段来源也不同（frontmatter `description` vs 用户输入的 `title`），合并后需要条件性参数说明，反而更难读。
- 两者成功响应同形：返回装载确认（`ok` / `loaded` / `message`）**并带 `body` 正文原文**（本回合 agent 立即可读）；同时把 `kind:name` 按时间序追加到会话级 `pref_skill.idx`。正文区由切换点重建 `pref_skill.ctx` 后经 sysAug 注入系统提示词末尾「已装载 skill / pref 正文」区（下次切换后可见）。本回合内未发生切换时，正文仅在工具响应历史中，下一轮普通 user 消息的 system 区不含它。重建取的是权威源的最新正文而非装载时快照，条目体可变。
- 写 `pref_skill.idx` 失败时返回 `internal` 错误（fail fast，不回落返回正文）。
- skill 查找顺序：先项目分区（`scope=workdir`）再全局（`scope=''`）；**索引存在但 FS 正文为空视为不存在**（正文以 FS 为准）。
- **副作用一：usage + 1**，且**按会话去重**：同一会话内同一 kind+name 只计一次（进程内 `sync.Map`，键 `sid\0kind\0name`，同名 pref 与 skill 互不影响）。语义是「使用次数」而非「取回次数」。
- 读侧 usage 上限 100：计数到达即返回 `quota` 错误（正常不会触发）。
- 错误信息：一类命中失败而另一类存在同名条目时，提示改用另一个工具——把拼错/选错变成可自愈的一步。
- 未进 top-20 的条目同样可以按 name 直取（天然绕过快照）。

**必要性**：全局 skill 位于 serve 数据目录，agent 的只读白名单只含 `users/<user>/` 子树，**agent 读不到全局 skill 正文**，`skill_load` 是必需机制而非优化。

### 6.1 写侧工具（LLM 侧）

LLM 通过两个管理工具（`skill_manage` / `pref_manage`）维护条目，每个工具以严格枚举的 `action`（save | delete | list）分支，与人类走设置页 API **完全同路径**（同一批底层函数，无第二套实现）：

| 工具 | action | 参数 | 底层函数 |
|---|---|---|---|
| `skill_manage` | save | name, description, body, scope（可选：project=当前项目，global=全局分区，缺省 project） | `saveSkillIn(scope, …)`，scope 由 `resolveToolScope` 解析 |
| `skill_manage` | delete | name, scope（可选，同上） | `deleteSkillIn(scope, name)`；未命中时提示改用另一分区重试 |
| `skill_manage` | list | 无 | `listAllSkills()`，返回 name+description+usage+scope（project/global），不含正文 |
| `pref_manage` | save | name, title, body | `savePref(login, …)` |
| `pref_manage` | delete | name | `deletePref(login, name)` |
| `pref_manage` | list | 无 | `listPrefs(login)`，返回当前 login 全部条目的 name+title+usage，不含正文 |

- **身份在 `setupToolbox` 构造期注入，分区经 scope 参数在调用期选择**：skill 写侧工具暴露可选 `scope` 参数（`project`=当前项目分区，`global`=全局分区，缺省 project），由 `resolveToolScope` 解析（空/project→workdir，global→空串，其他值报 invalid）；pref 写侧闭包绑定 `login`，作为 `pref` 表主键天然隔离，无需额外权限判断。
- **授权与设置页逐条对齐，不因走工具而放宽**：
  - skill 写侧（`skill_manage` 的 save/delete）额外要求 admin，对应设置页 `POST/DELETE /api/skills` 的 `requireAdmin`；非 admin（含 login 不存在）一律返回 `forbidden`。判断走 `isAdminLogin(login)`，在工具执行时查库，admin 身份变更即时生效。list 无需 admin。
  - pref 写侧无需额外判断：设置页本就是 `requireSelfOrAdmin`（非 admin 只能操作自己），而工具闭包已绑定 `login`，天然只够得着本人，与设置页同权。
- **全局 skill 保持 admin-only**：LLM 可经 `scope=global` 写全局分区，但 skill 写侧整体仍要求 admin，因此全局分区实际仍只有 admin 身份（人类经设置页 API，或 admin LLM 经工具）可维护，语义与设置页一致。
- **不引入来源标记**：不新增 `created_by` 一类字段，LLM 写入与人类写入在存储层不可区分。
- 校验下沉到底层入口（`checkEntryName` / `checkEntryDesc`），API handler 与工具共用同一函数：kebab-case（沿用 `skillNameRe`）、name ≤ 64、description/title ≤ 200，body 不设限；均先 TrimSpace 再校验。
- pref 的 `title` 随每次保存更新（upsert 覆盖），不再是「仅创建时输入」。
- `skill_manage` 的 save 整目录替换同名 skill（正文与附件）；省略 attachments 保留现有附件，传空对象清空附件。写入前应先 `skill_load` 读取，避免无谓覆盖；save/delete 缺任一必填参数报 invalid。

## 7. 召回通道

| 通道 | 触发者 | 约束 | 常驻成本 |
|---|---|---|---|
| 常驻清单（top-20 的 name: description） | 系统（排序快照） | K=20、description ≤ 200 | 有 |
| `skill_load(name, file?)` | agent / 用户 | 按 name 直取；省略 file 返回正文与扁平附件清单，传 file 仅读附件（不计数、不注入、不受 top-20 约束） | 0 |
| `pref_load(name)` | agent / 用户 | 按 name 直取，必须已知名字 | 0 |
| `skill_manage`（save/delete） | agent | scope 参数选择项目/全局分区（缺省 project）；仅 admin；校验同写入侧 | 0 |
| `pref_manage`（save/delete） | agent | 仅本人（构造期绑定 login）；校验同写入侧 | 0 |

- 项目级 skill 因位于工作目录内，agent 可绕过 `skill_load` 直接 `fs_read`。这是**位置**决定的冗余通道，接受且不禁止（该路径不计数）。

## 8. playbook

**playbook 已移除**：早前的 `serve/sum_playbook.go` 扫 `<project>/.botany/playbooks/*/INDEX.md` 注入「目录名: h1」扁平列表的机制已删除，`.botany/playbooks/` 目录亦不复存在（已被 skill/pref 体系取代）。

## 9. 失败与降级矩阵

| 情形 | 行为 | 禁止 |
|---|---|---|
| 快照缺失（冷启动 / 新项目 / 新用户） | 会话启动时同步 `rebuildSkillIndex` + `cleanOrphanScopes` | 空集、内置种子排序 |
| 条目集合变化（保存 / 删除） | 同步 rebuild 该分区 | 等下一次定时 |
| 快照有 name、FS 正文已删 | `skill_load` 视为不存在（正文以 FS 为准） | 报错阻塞注入 |
| skill `description` 为空 | 仍入索引，清单只渲染 `name` | 静默丢弃整条 |
| 项目级条目超 100（agent 绕过写入侧） | 读取侧可见性兜底（list 能看出） | 静默截断 |
| 全局超 100 / description > 200 / name > 64 | 写入侧**拒绝并报错** | 截断、降级 name-only |
| 排序并列 | `name ASC` 字节序 | mtime、map 迭代顺序、`sort.Slice` 稳定性 |
| 「没有识别出场景 / 意图」 | **概念不存在** | 保留降级分支代码 |
| LLM 写侧 name / description 非法 | 底层校验拒绝并报错 | 截断、自动改名 |
| LLM 写侧超 100 条 | 拒绝并报错 | 静默截断 |
| 非 admin 会话调 skill 写侧工具 | `forbidden`（与设置页 `requireAdmin` 同权） | 静默放行 |
| LLM 删除 skill / pref | skill 连同目录删 + rebuild；pref 删行 | 软删除、回收站 |

## 10. 数据表

```sql
-- pref：按用户隔离的偏好条目（全量入 DB，权威用户数据，行级 CRUD）
CREATE TABLE IF NOT EXISTS pref (
    login    TEXT    NOT NULL DEFAULT '',   -- 归属用户 login；'' 为全局行
    name     TEXT    NOT NULL,
    title    TEXT    NOT NULL DEFAULT '',   -- 保存时用户输入，清单区显示用，随每次保存更新
    body     TEXT    NOT NULL,              -- 空串合法
    usage    INTEGER NOT NULL DEFAULT 0,
    rank     INTEGER NOT NULL DEFAULT 0,
    updated  DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (login, name)
);

-- skill：skill 索引表（FS 派生缓存，可整表重建）
CREATE TABLE IF NOT EXISTS skill (
    scope        TEXT    NOT NULL DEFAULT '', -- ''=全局；否则为项目 workdir
    name         TEXT    NOT NULL,
    description  TEXT    NOT NULL DEFAULT '', -- FS frontmatter 的派生缓存
    usage        INTEGER NOT NULL DEFAULT 0,
    rank         INTEGER NOT NULL DEFAULT 0,
    updated      DATETIME DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (scope, name)
);
```

- **不变量：派生缓存与权威数据分表。** `skill` 表是 FS 的派生缓存（可整表重建）；`pref` 表是权威用户数据（行级 CRUD）。
- 两表都带 `update_*_updated` 触发器维护 `updated`（仅诊断）。
- v1.0 的 `skill_order` 表、`computed_at`/`kind`/`score` 字段全部废弃。

## 11. 已决项（v1.0 未决项的收敛）

| 原编号 | 结论 |
|---|---|
| U1 `score` 公式 | **关闭**：usage 即全部排序数据，无 score |
| U2 `scope_key` 口径 | **关闭**：项目标识 = workdir 绝对路径 |
| U3 附属文件读取 | **关闭**：`skill_load(name, file=…)` 读取根目录普通附件；扁平文件名白名单、拒路径/符号链接、不计数、不注入。附件清单最多 100 条，单附件文本最多 64KB（超限截断并标记），二进制拒绝 |
| U4–U8 | slash-command 落地形态、pref 是否进 slash-command、正文结构约定、刷新频率、快照缺失判定点——均未实装，保持未决 |
