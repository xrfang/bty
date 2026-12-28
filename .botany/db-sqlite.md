# bty 数据库：schema 应用、升级机制与运维规则

（SQLite 通用陷阱——DSN/锁/WAL/agentic sqlite 工具边界——已迁入 global skill `sqlite-gotchas`，此处只留 bty 专属内容。）

## 数据库 schema 应用机制

- DB 为 SQLite（modernc.org/sqlite，WAL + foreign_keys），单文件 botany.db。
- schema 文件全部在 `assets/schema/*.sql`，通过 embed 打进二进制。
- 应用入口：`internal.OpenDB()`（internal/db.go）→ `dbop.InitTables(db, &schemaFS{})`，按文件名排序执行所有 .sql。serve 和 gateway 两个进程都走这个入口（gateway/cmd_gateway.go 调 internal.OpenDB）。
- 约定：schema 文件必须幂等（CREATE TABLE/INDEX/TRIGGER IF NOT EXISTS），每次启动重放，无版本化迁移机制。
- 因此"加表/加索引"= 新增一个 .sql 文件即可；但"改现有表字段"没有迁移通道，需要运维级手工处理。
- 历史上的一次性运维迁移脚本（如 uid→login 路径迁移）用完即删，不留代码内兼容逻辑。
- 例外：`assets/schema/tasks/` 下的 DDL（tasks/task_steps 表）不经过 schemaFS，由 serve 启动时 `initTasksDB()`（serve/aux_tasks_db.go，Handler 内 loadConfig 之后调用）应用到独立用户级文件 `<workdir>/tasks.db`（与 botany.db 平级）。schemaFS 天然隔离该目录，serve/gateway 主库不会建这两张表。
- 库中 tasks 表的物理列顺序与 `assets/schema/tasks/tasks.sql` 声明顺序可能不同（补列只能追加到末尾）。代码全部按列名显式 SELECT/扫描，不依赖列位置，故顺序不一致无害。

## bty 的 DSN 构造点（改连接参数时两处都要同步，pragma 语义见 skill sqlite-gotchas）

- `internal/db.go` OpenDB（serve/gateway 主库 botany.db）
- `task/store.go` Open（tasks.db，CLI 与 serve 并发写）

## 结构检查与升级机制（程序建暂存库 + 启动期 promote）

### 纯程序检查（不依赖 LLM）

- `internal/schema_check.go`：`canonicalDB()` 把内置 DDL 应用到 `:memory:`（连接池必须=1，否则每个连接是独立库），得到"期望结构"；与真实库做**单向**比对（期望→真实），真实库中属于另一 group 的对象不误报。
- 导出 `DiffDB(db, group)`、`DiffTasksDB(db)`，返回 `[]SchemaDiffItem{Kind,Name,Table,Detail}`。table 差异精确到列（`PRAGMA table_info` 归一化比对），index/trigger 比归一化 DDL 文本。
- `internal/schema_ddl.go`：`SchemaSQL(group)` / `TasksSchemaSQL()` 按文件名排序拼接内置 DDL 原文（`bty schema` 输出与报告文本用）。
- 启动接入：`internal.OpenDB` 建表后自检主库（group=serve/gateway），serve 另在 `initTasksDB` 后 `assertTasksSchema()` 自检 tasks.db；差异非空即启动失败（不再只记日志，也没有 banner）。

### serve 升级流程

见 self-upgrade.md：候选二进制建 `<库>.new`（stagedb.go）→ 备份（backup.go）→ 装二进制 → 新进程 `OpenDB` 首行 promote（promote.go）→ 结构自检非空即启动失败。代码内禁止任何兼容/迁移/兜底逻辑；备份是强制前置。
