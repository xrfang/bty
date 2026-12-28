# 自升级与数据库升级

## 新流程：LLM 执行暂存库迁移（stagedb 程序化重建已废弃）

一次点击不再串行完成迁移。applyUpdate（`serve/selfupdate.go`）三分支：

1. **库结构无差异** → 直接 `InstallBinary` + 延迟重启，前端进 restarting 轮询（不建备份目录、不存旧二进制）。
2. **有差异且已存在暂存库**（`HasStaged(workDir, group)`：某库 `.new` 存在且清单里有非空 version）→ 安装重启，新进程 promote 换装。
3. **有差异且无暂存库** → `RemoveStagedFiles(workDir, group)`（清两库的全部 `.new`/清单/`-wal`/`-shm`/`-journal`，防上一轮旧 blob 被换装）→ `PreUpgradeBackup`（只建备份目录 + 存旧二进制，**不做库快照**）→ `tools.AddRWPath(cf.Path())` 给 LLM 开读写权限 → `startUpgradeTask` 创建迁移任务，接口返回 `upgrade_required` + `task_id` + `pending_version` + `backup_dir`。用户到 agent chat 按任务里的《LLM 迁移指令》构建 `botany.db.new` / `tasks.db.new` 并搬数据自检；完成后**用户到设置页再点一次升级**，走分支 2 安装重启 promote。

- 升级任务骨架（`serve/upgrade_task.go`，恢复自 9c730c6）：`purgeStaleUpgradeTasks`、`latestPendingUpgrade`、`GET /api/updates/pending`、`PendingUpgrade/ApplyUpgradeRequired`，指令正文全部为新版 LLM 迁移指令。
- gateway 同构：`gateway/schema.go` + `/api/admin/schema`（结构差异 banner）、`gateway/upgrade_manual.go`（人工升级说明）恢复；`gateway/api_admin_artifacts.go` apply 走同三分支逻辑。
- 前端：system-tab 点「安装」**先 await applyUpdate 成功且非 upgrade_required 后才 setRestarting** 进轮询（时序修正，旧版是先 set）；`use-upgrade-poll.ts` 去掉 versionRank/targetRank 判断——每 2s `getUpdateState()` 请求成功即 onDone，catch 继续等，30s 超时报 failed。upgrade_required 弹迁移 UI，confirmMigrate 跳 chat 带 task id。
- chat 页只做两件事：解析 `?upgrade=<task_id>` 并在 WS/模型就绪后自动发送「请执行<task_id>」；**没有末步收尾**——`upgrade_finalize` 工具从未存在，原先的 finalizing 遮罩 / `useUpgradePoll` 收尾轮询 / `getPendingUpgrade` 客户端函数已删除（`GET /api/updates/pending` 后端仍在，前端已无消费者）。安装重启的反馈统一走 system-tab 的 restarting 轮询。

## promote 契约（internal/promote.go，不变）

- `PromoteStaged(workDir, group)`：版本、护栏、成组 rename 与回滚；换装发生在新进程 `OpenDB` 内。
- `FinishUpgrade(workDir, group)`：两库自检通过后把 `<库>.old` rename 进 `<workDir>/backup/pre-upgrade/<库>`（同名覆盖恒一份），`.old` 不存在时静默跳过。
- `HasStaged` / `selectStaged` / `RemoveStagedFiles`：`.new` 有清单才算待装；`.new` 在但清单缺失/不可解析 = 半成品，**先 LogStaged 再删**、本库继续用旧库（两库独立，允许一换一不换）。
- **guardStaged 零差异才换**：新进程 promote 前比对主库与暂存库结构，零差异才允许 rename 换装。
- `<库>.new.json` 清单必须带 `version` 字段（形如 V967，取自 VersionRank），promote 用于版本判定。

## LLM 迁移执行者边界

- 主库 botany.db / tasks.db 全程**只读**；只写 `.new` 文件。
- 禁止：安装/替换二进制、重启/停止服务、调用任何升级接口、触碰 backup 目录。
- 程序升级（InstallBinary + 重启 + promote 换装）由代码完成，promote.go / backup.go / db.go 不改。

## 文件与产物语义（workdir 下）

- `<库>.new`：暂存库，必须与主库同目录（同一文件系统 rename 才原子）。
- `<库>.new.json`：审计清单，须含 version 字段。
- `<库>.old`：promote 换下的旧库；两库自检通过后由 FinishUpgrade 归档进备份目录（换库成功但自检失败的现场里它是老库唯一副本，promote 的 recoverInterrupted 也只认它）。
- `promote-error.log`：promote 失败/回滚记录。
- `backup/pre-upgrade/`：旧二进制副本 + 换库时归档的旧库副本（`botany.db` / `tasks.db`），无版本号无时间戳，恒一份覆盖。库副本只有换库那一刻才出现，迁移完还没点升级时目录里只有二进制。

## 关键约定与陷阱

- `.new` 必须与主库同目录；暂存库构建完必须 checkpoint/close 才是可用文件（新库页多半还在 .new-wal 里）。
- promote 时必须删旧库遗留的 -wal/-shm，否则新库继承旧 WAL 页会损坏。
- 造差异别用 `DROP INDEX`：`openDBAt` 每次打开跑 `dbop.InitTables`（CREATE INDEX IF NOT EXISTS）会把索引补回，DiffDB 恒 0；要造真实差异就改表/列（重建成不同类型、删表、加多余列）。造差异用原生 `sql.Open` 改库。
- promote/FinishUpgrade 调用点：`internal.Config.Load` → `OpenDB(group)` 内 promote + 主库自检；serve 另在 `initTasksDB` 后 `assertTasksSchema`，两库都过才 FinishUpgrade；gateway 只有 botany.db。
- 双向比对（`internal/schema_check.go`）：表按列签名双向比对忽略列序；索引按 unique/partial/列序列；视图/触发器比归一化文本。`DiffDB` 把另一部署形态（serve↔gateway）建的对象当合法。
- root 运行 `bty` 时 `main()` 先走 `setup()`，命令集只剩 gateway/install/uninstall；验证 agent 侧链路用普通用户身份。
- gateway `cmd_gateway.go` 保留 `FinishUpgrade` 与 `checkSchema(db)`。
- sandbox 命令走 landlock，默认看不到数据目录；LLM 迁移前需 `tools.AddRWPath`。
- **沙箱内文件跨目录 rename 恒返回 EXDEV**（`Invalid cross-device link`；目录 rename 正常，目标父目录经 symlink 解析回源目录则放行）。promote 的换装全在同目录，故可照常演练；`FinishUpgrade` 归档是跨目录 rename，在沙箱里必然失败（只掉一条「归档旧库失败」日志，服务照常启动），归档落盘只能在真机同文件系统上验证。
- 演练换库现场别直接 `cp` 被杀进程留下的 `botany.db`：WAL 模式下数据还在 `-wal` 里，副本会是空库。先 checkpoint（`PRAGMA wal_checkpoint(TRUNCATE)`）再复制。
- 半成品清理的三个落点：`selectStaged` 的半成品分支（启动自检时）、`RemoveStagedFiles`（点升级建任务前）、`removeStagedFile` 的删除列表含 `-journal`（热回滚日志会让只读打开报 `SQLITE_READONLY_ROLLBACK`，扩展码 776，驱动只回码不回符号名）。

## 已废弃（随 stagedb.go 删除作废）

程序化暂存库重建（`internal/stagedb.go` 的 BuildStaged）、`cmd_migrate.go`（migrate --build CLI）、`migration-failed-*`/`migration-blocked-*` 报告目录、StageAbortMessage、相关测试文件（stagedb_test.go / cmd_migrate_test.go）均已删除。历史 checkpoint 教训不再适用，迁移改由 LLM 按任务指令完成。`internal/promote_support.go` 仍被 promote 使用（保留），其中一条日志文案含 "stagedb:" 字样属残留文案，不影响功能。
