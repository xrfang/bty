# skills — 出厂默认 skill 内容源

本目录存放 **botany 出厂默认 skill 的源文件**。它们是随项目版本管理的静态内容；serve 运行时读取的 skill 在 serve 数据目录（全局分区）与各项目的 `.botany/skills/`（项目分区），本目录内容不自动装入，由 `skill_manage(action=import)`（admin，global 分区）显式重建全局索引。

## 内容性质

这里的 skill 都是**参考资料类**——"做某件事的知识"，按需查阅，不是行为纪律（行为纪律见 `../prefs/`）。每个条目在 agent 的 skill 清单中占一行（name + description），正文由 agent 在执行对应操作前通过 `skill_load` 取回。

## 格式约定

- 一个 skill 一个子目录，目录名 = skill 名（kebab-case）
- 目录内必须有 `SKILL.md`，头部为 YAML frontmatter（`name` + `description`），description 是唯一常驻判定依据，须写清用途与触发时机
- 附属文件（脚本等）放在 skill 目录内，正文中以相对路径引用

## 当前条目

| skill | 触发条件（description） |
|---|---|
| `lang-verify` | 任何代码修改完成、进入验证阶段前必须加载：按语言跑完整验证（Go 三件套/前端四件套）并遵守 replace/reflect/单测红线；未改代码时不用 |
| `compat-migration` | 修 bug 或加功能涉及数据库结构变更、数据修复、配置/文件格式变更时加载：按运维级直接修正状态，禁止写兜底/兼容/迁移代码；纯代码逻辑修复不涉及状态变更时不用 |
| `git-staging-rules` | 用户 stage 了你的修改、你要继续改同一文件、涉及 stash、或用户要求执行 git 提交时加载；无 staging/提交场景的日常开发不用 |
| `dot-botany-migration` | 发现 .botany 下存在 atlas/ 或 playbooks/ 旧结构、需要迁移到新体系时加载；新体系 .botany（扁平 *.md）日常维护不用 |
| `time-discipline-cases` | 遇到"该不该停/该不该问/用户这句话算不算授权/要不要继续深挖"等判断时加载对照判例；判断明确、无停点争议时不用 |
