# schema 比对器（internal/schema_check.go + schema_sig.go）

## 定位
- `DiffSchema(actual, expected, allowed)`：真实库 vs 内置 DDL 的双向比对，输出 `SchemaDiffItem{Kind,Name,Table,Detail,Fatal}`。
- 表差异按语义比（列定义 + 表级约束），index 按语义比，其余对象（view/trigger）只能比归一化 DDL 文本——SQLite 没有对应 PRAGMA，是能力边界。
- `DiffDB`（botany.db，按 serve/gateway 形态）与 `DiffTasksDB`（tasks.db）。

## SQLite PRAGMA 实证要点
- `PRAGMA index_xinfo(idx)` 列：seqno, cid, name, desc, coll, key。`key=0` 是附加列（rowid/表达式），不属于索引键；`desc=1` 表示 DESC；`coll` 给出该索引列实际使用的排序规则（受列声明 COLLATE 影响）。表达式索引的 name 为 NULL。
- `PRAGMA index_info` **不**给 desc/coll，只能给列名。
- `PRAGMA foreign_key_list` 的**列数随 SQLite 版本变化**（有的 8 列含 match，有的 7 列）。按固定位置 Scan 会 panic，必须先 `rows.Columns()` 再按列名取值。
- `PRAGMA index_list` 列：seq, name, unique, origin, partial；origin='u' 表示 UNIQUE 约束（隐含索引）。
- `PRAGMA table_xinfo` 的 hidden：2=虚拟生成列，3=存储生成列。
- 部分索引的 WHERE 谓词**没有任何 PRAGMA 能取到**，只能从 sqlite_master 的建索引语句文本里解析（找第一个右括号之后的 WHERE）。

## 表达式归一化
同义写法（引号、空白）必须归一化后才能比较，否则误报。`normalizeExpr` 规则：双引号/反引号标识符**剥掉引号**（`"a"`、`` `a` `` 与 `a` 等价），单引号字符串字面量原样保留（`'a'` 去掉引号就变成标识符了），折叠空白、去掉标点两侧空白。注意 `status IN ('a','b')` 与 `status  IN ( 'a' , 'b' )` 归一化后必须一致。

## 差异清单的用途

`DiffDB`/`DiffTasksDB` 的输出用于「是否需要整库重建」的门与报告文本（`report.md`），差异报告同时作为 LLM 迁移任务的输入（LLM 据此建 .new 库并搬数据）。SQLite 不支持 ALTER 改 CHECK/外键/UNIQUE/生成列——这正是放弃增量路径、任何非零差异一律整库重建的原因。

### RENAME 临时名的坑（2026-11 事故根因）

- 两库连接串都带 `foreign_keys=1`（`internal/db.go`、`task/store.go`）。此时 `ALTER TABLE vendors RENAME TO vendors_old` 会让 SQLite 把所有**子表**建表语句里的 `REFERENCES vendors` 改写成 `REFERENCES "vendors_old"`，改写结果直接写进 sqlite_master；随后 `DROP TABLE vendors_old` 就留下悬空引用。
- 该损坏**只在写入子表时暴露**：迁移 agent 只在 INSERT INTO models 时收到 `no such table: main.vendors_old`，而当时已宣告迁移完成、升级完成，失败被放大成两次 PANIC（serve/api_config_copy.go importSyncData）。
- 自检必须查 `WHERE type='table' AND sql LIKE '%REFERENCES%'`，只查被重建表（`WHERE tbl_name=<表>`）发现不了子表被改写。
- 新机制下不再有人执行 RENAME：重建走「建 .new 全新建库 → 纯 INSERT 搬数据 → rename 换文件」，但要记住 promote 成组替换时同样要清旧库的 -wal/-shm，否则新库继承旧 WAL 页即损坏。
- `DROP TABLE` 父表在 foreign_keys=1 时执行隐式 DELETE：ON DELETE CASCADE 会连带删掉子表行，无级联则报外键错误。

## AUTOINCREMENT / 隐含索引的坑

- AUTOINCREMENT 的权威判定是建表语句里的 `AUTOINCREMENT` 关键字（sqlite_master 原样保留建表语句）；`sqlite_sequence` 里只有**插入过数据**的表才登记，因此只能当补充信号，且查询时表可能不存在（错误要吞掉）。
- `sqlite_autoindex_<表>_N` 是 UNIQUE 约束的隐含索引名，序号随表内其它约束数量变化；两侧序号不同不代表语义不同，所以 UNIQUE 约束签名只输出列集合，不输出索引名。
- `PRAGMA index_xinfo` 对隐含索引同样可用，`index_list` 的 origin='u'/'pk' 区分了约束来源。

## 期望库构建：必须严格模式
期望库（canonicalDB）不能用 `dbop.InitTablesLenient`：它把 CREATE INDEX/TRIGGER/VIEW 的失败按 Lenient 跳过，期望结构残缺会让真实库里正常存在的对象被误报「多余」。改为 `applyDDLStrict`：用 internal/sqlsplit.go 的 `splitSQL` 逐条执行，任何一条失败直接返回错误（含文件名）。

`splitSQL` 是 SQLite `sqlite3_complete()` 词法状态机的纯 Go 移植（dbop v2.6.0 起已删除 `dbop.Dialect` / `sqlite.Dialect()` / `Kind` / `InitTablesLenient`，本仓库自带这份切分逻辑）。不能用 `strings.Split(sql, ";")`：触发器体内、字符串内、注释内的分号会把一条语句切碎。切分陷阱用例：触发器体内分号、`DEFAULT 'a;--b'`、块注释内分号、连续 `;;`、纯注释文件、`[e;x]` 方括号标识符。

## 表级约束与索引细节比对（2025-11）

- 新增 internal/schema_sig.go：tableConstraintSig 汇总 CHECK / 外键 / 表级 UNIQUE / 生成列 / AUTOINCREMENT，输出归一化字符串供比对。
- CHECK 表达式从建表语句解析（parseTableDefs + normalizeExpr）；生成列取 PRAGMA table_xinfo hidden=2/3；UNIQUE 取 index_list origin='u'。
- 索引签名 indexSig 含 unique/partial/列(名+COLLATE+升降序)/WHERE 谓词；表达式索引退化为归一化 DDL 文本。
- 期望库必须严格建表（applyDDLStrict），否则建不出的索引被跳过会误报「多余」。
- 真实 tasks.db 的 status CHECK 含 'waiting'（内置 DDL 无），比对器可检出「表级约束不一致」。

## 删 DDL 文件 ≠ 删库里的表/列（2026-11-05）

- 删掉 `assets/schema/serve/*.sql` 只改变「期望结构」，既有库里的表/列/索引照旧存在。
- `DiffDB` 中「多余表」是 Fatal（触发整库重建门），多余索引/触发器仅提示，多余列只体现为表签名差异 —— 三者都不会自己消失。
- 结论：删 DDL 必须配一次性运维 SQL（DROP TABLE / DROP INDEX 后再 ALTER TABLE ... DROP COLUMN，因为 SQLite 不允许 DROP COLUMN 作用于被索引列），不能指望升级流程清干净，也不能在代码里写迁移。

## 新增列 + 引用该列的索引：旧库 fail-fast 的落点（2026-12）

- 只改 canonical DDL 后，旧库在新二进制下启动会先在 `dbop.InitTables` 阶段死掉：`CREATE INDEX ... ON tasks(sched_id)` 引用了尚未存在的列，报 `SQL logic error: no such column: sched_id`，比 `assertTasksSchema` 的「缺列」报告更早。结果一致（拒绝启动、不带半套库），但日志文案容易让人误以为是 DDL 语法问题。
- 反过来，**缺失的索引会被启动期 `CREATE INDEX IF NOT EXISTS` 自动补齐**（`openDBAt`/`task.Open` 都跑 InitTables），所以一次性运维加列只需 `ALTER TABLE ADD COLUMN`，不必手工建索引；加列后 `DiffTasksDB` 的差异会从「缺列+缺索引」降为「仅缺索引」，启动后清零。
- `ALTER TABLE ADD COLUMN ... NOT NULL DEFAULT ''` 在 SQLite 中对旧行会直接回填常量默认值（不需要重建表），这是加列路径唯一安全的小步操作；改类型/改约束/改 CHECK/外键仍必须整库重建。

## 比对器的几个易错点（改动时注意）

- 表级 `CONSTRAINT ck CHECK (...)` 的 `kind` 是 `constraint`，判断「是不是 CHECK」只能看**有没有解析出表达式**，不能看 `kind`；否则带约束名的 CHECK 会被静默丢弃（漏报）。
- 外键签名按 `id/seq` 拼完后必须再 `sort.Strings`：声明顺序不是语义，不排序会把顺序对调误报成差异。
- 生成列签名必须带存储方式（`VIRTUAL`/`STORED`，取自 `table_xinfo` 的 hidden=2/3），否则两者切换漏报。
- 表级约束/索引差异的 Detail 里都写了「不支持 ALTER，需 DROP 重建 / DROP 后重建」——这句是给 LLM 的动作指令，改文案时别删。
- `DiffSchema` 只在表两侧都存在时才深比，所以 `tableConstraintSig` 的「表不存在」错误路径不可达；但 DDL 解析失败会让整个比对返回 error，调用方（cmd_schema、gateway 启动检查）按 Fatal「比对失败」处理，这是期望行为。

## 双判据口径（2026-12 schema 门评审后定稿）

- 门判据统一：**agent 侧用 `SchemaProbe.Blocking()`**（SelfHealable，缺失对象可自愈即放行）；**gateway 侧用 `Changed()`**（gateway 无动态 DB 升级，任何结构差异均需人工迁移，全阻断）。
- `cmd_install.go` preInstallSchemaCheck 按 target 区分：gateway 库不存在直接跳过；错误报告按 target 过滤 SelfHealable。
- `gateway/api_admin_artifacts.go` 与 `gateway/schema.go`（admin banner）均用 Changed() 口径，banner 汇总所有差异表名。
- G4：DiffSchema 对缺失的 UNIQUE 索引增加自愈前提校验——目标表有存量数据时降级 SelfHealable=false（CREATE UNIQUE INDEX 可能因重复值失败），空表仍可自愈。
- G3：root CLI 已注册 schemaCmd()，`exe schema --json target` 在 root 安装门可用。
