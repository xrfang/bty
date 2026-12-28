---
name: dot-botany-migration
description: 发现 .botany 下存在旧结构需要迁移时加载；新体系日常维护不用
---

# .botany 目录迁移指南

旧版 `.botany` 目录有两个子目录：`atlas/`（项目经验笔记）与 `playbooks/`（操作手册）。新体系下 `.botany` 不再有这两个子目录：经验笔记直接放 `.botany/*.md`（扁平），操作手册并入 skill 体系。

## 迁移内容与步骤

### 1. atlas 笔记：上提一层

- 把 `.botany/atlas/*.md` 移动到 `.botany/*.md`（文件名与内容不变）。
- atlas 的子目录（如有，存放的是不进索引的次要笔记）里的 `.md` 一并上提；上提后它们会进入提示词索引，若不希望某些笔记常驻索引，与用户确认后删除或合并。
- 迁移后删除空的 `atlas/` 目录。

### 2. playbooks：转为 skill

- 读取 `.botany/playbooks/<手册>/INDEX.md`，取首行 `#` 标题作参考，拟定 skill 名称（kebab-case）与一句话 description（用途与触发时机，用于意图匹配）。
- 用 `skill_manage` 保存：`action=save`，body 为 INDEX.md 的操作步骤正文（可整理润色，但不得丢失步骤语义）。分区选择：项目相关的放项目分区，跨项目通用的放全局分区。
- 手册目录下的辅助脚本：随 `skill_manage` save 一并保存（可整理进正文或以相对路径引用），并更新正文中的引用路径。
- 迁移前先 `skill_load` 确认目标分区没有同名 skill，避免覆盖；若全局分区已有同名同内容的 skill（手册曾与 skill 重复），直接删除旧手册即可。

### 3. 收尾

- 全部迁移完成后删除 `.botany/playbooks/` 目录。
- 最终 `.botany` 下只应剩：`*.md` 经验笔记 + 其他新体系目录；原 playbooks 手册已转为项目级 skill，由 `skill_manage` 管理。
