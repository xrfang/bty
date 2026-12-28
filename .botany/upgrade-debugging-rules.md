# 版本升级调试规则：禁止运维式修库

调试"版本升级导致数据库结构变更"相关问题时，**绝对不允许做运维操作**（手动 UPDATE/ALTER/DROP 修库、手动改任务状态、手动删 `*.db.new`/`.old` 来"消除"差异等）。

原因：升级由程序 + LLM 迁移任务完成——备份成功后建迁移任务交给 LLM，LLM 按 `assets/schema` 建 `<库>.new` 并搬数据，收工后安装并重启，启动最早期 promote 成组换装，随后结构自检非空即启动失败。数据库当前对不对不重要，重要的是**让升级流程本身变正确**。手动修库会掩盖流程 bug，使下次升级再次踩坑。

调试方向：`serve/selfupdate.go: applyUpdate`（备份→建迁移任务→LLM 迁移→安装重启的链路）、`internal/promote.go`（版本与护栏、成组 rename 与回滚）、`internal/backup.go`、`internal/schema_check.go`（结构自检）。迁移任务走 task 系统，由 LLM 执行。

## 现场判定顺序

1. 启动失败且报「结构与运行期 DDL 不一致」→ 看 promote 护栏日志与 `<datadir>/*.db.new` 是否还在：护栏判定不一致时 promote 不替换、不删除，服务随后被自检拦下。
2. `/api/updates/pending` 返回 pending → 库结构有变更、迁移任务已建、等 LLM 迁移收工后重新发起安装；去 task 系统看迁移任务状态。
3. 迁移中断留下半成品 → applyUpdate 会清掉上一轮的 `.new`/`.old` 残留再重建迁移任务，不需要手工清理。

此规则在升级机制稳定前长期有效。
