# bty 目录下的 skills/ 与 prefs/ 是种子，不是运行时数据

`PROJECT_HOME/skills/` 和 `PROJECT_HOME/prefs/` 是 bty 项目（agent 本身）的**种子目录**，进 git、类似源码。它们与系统运行时的 skill/pref **完全无关**——运行时的 skill/pref 由 skill_manage/pref_manage 管理，落在用户数据目录，不在项目仓库里。

因此：

- 不要把 `PROJECT_HOME/skills/<name>/SKILL.md` 当作某个 skill 的"正本"或存储位置去解释、比对、清理。
- 项目分区（scope=project）的 skill 正文实际落盘在 `.botany/skills/<name>/SKILL.md`，这与"`.botany` 只放扁平笔记"的约定表面冲突，但它是合法结构，不是垃圾文件。
- 判断一个 skill 属于哪里，用 `skill_manage list` 看 scope，不要看文件在哪个目录。
- 种子目录的内容变更属于改 bty 源码（走 git 流程）；运行时 skill/pref 的增删改走 skill_manage/pref_manage，两者不可混为一谈。
