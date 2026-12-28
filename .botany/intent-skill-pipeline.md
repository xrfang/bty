# 意图识别与 pref/skill 触发管线（结论态）

权威设计见 `docs/skill-pref-pipeline-design.md`（v1.1），本篇只留结论与坐标。

## 一句话结论

没有意图识别模型、没有场景词典、没有标签、没有分级。管线只有一层：**skill = FS 正文 + DB 索引（派生缓存），pref = 全量入 DB → rebuild 按 usage 物化 rank → 注入「- name: description/title」单段清单（top-20）→ 正文一律 `skill_load`（skill）/ `pref_load`（pref）按需装载：正文随工具返回，kind:name 按时间序追加到会话级 `pref_skill.idx`；切换（task_next_step Redirect 成功）后重建 `pref_skill.ctx`，由 sysAug 注入系统提示词末尾「已装载 skill / pref 正文」区**。场景、意图、分级三个概念不存在。

## 关键代码位置

- `serve/aux_chat.go` `loadStaticPrompt` 拼系统提示词；`renderSkillPrefList` 追加清单段；结果写 `<hist>/prompt.ctx` 并优先复用 ⇒ 系统提示词按会话冻结，清单改动「下一会话生效」。
- `serve/aux_chat.go` 会话启动 `rebuildSkillIndex` + `cleanOrphanScopes`；`renderSkillPrefList` 合并排序取前 20。
- `serve/aux_skills.go`：`skillsRoot()` = `cf.Path()/skills`；`rebuildSkillIndex` 扫 FS frontmatter 写 skill 表；`skillQuota=100`。
- `serve/aux_prefs.go`：pref 全 DB 读写，`prefQuota=100`。
- `serve/tool_load_skill.go`（`skill_load`）/ `serve/tool_load.go`（`pref_load`）：共用 `loadSeen` 会话去重与 `bumpOnce`（usage+1）、共用 `appendIdxEntry` 把 `kind:name` 追加到会话级 `pref_skill.idx`（纯文本、按时间序、不去重）；pref 成功响应带 `body`，skill 成功响应带 `content` 与扁平 `files`；`skill_load(file=…)` 仅读附件，不计数、不写 idx、不注入（写 idx 失败返回 internal，fail fast）。注册点 `serve/agent.go`。
- `serve/tool_load.go` 的 `rebuildLoadCtx(login, workdir, sid)`：读 idx → 按 kind+name 去重（保首次顺序）→ 从权威源重新取正文（pref 走 `getPrefMerged`，skill 走项目分区优先的 `getSkillIn`）→ 覆盖写 `pref_skill.ctx`。读错误（非 NotExist）直接炸，不静默降级。
- `serve/tool_accum.go` 的 `toolCallAccum.needRebuild`：`Redirect` 在 `client.Redirect` 成功后置位（失败不触发）；`consumeRebuild` 取走并清位。`serve/aux_chat.go` 的 `SetSystemPromptAugmenter` 闭包开头消费标志：置位则先 `rebuildLoadCtx` 再 `renderLoadedCtx`，重建失败 chatlog 并在系统提示词输出显式告警。时点在整批工具结束后的下一轮请求组装，覆盖同批全部 idx 写入。不新增 SDK hook、不改 openai 库。
- 正文只能走 sysAug 通道：openai 库 `client.go` 的 `quest = pendingRedir` 会丢弃本批工具结果，正文若只放在 tool result 里在 `task_next_step` 后必丢（正文活在系统提示词）；故 load 同时写 idx，切换点重建后由 sysAug 注入。
- 写侧 `skill_manage` / `pref_manage` 与设置页 API 完全同一条代码路径，无来源标记；授权：项目分区 skill 人人可管，全局分区仅 admin（执行时查库）。

## 两个 workdir 陷阱（最容易踩）

- `cf.Path()` = **serve 数据目录**（默认 `~/.local/share/botany`）→ 全局 `skills/` 在这里。
- `paths.Home` = 会话 workdir = **项目目录** → 项目 `.botany/skills/` 在这里。
- agent RO 白名单只含 `users/<login>/` 子树 ⇒ **全局 skill 正文 agent 读不到，`skill_load` 是必需机制**；项目级条目在 workdir 内可被 agent 直读（不计数）。
