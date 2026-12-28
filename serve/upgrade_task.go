package serve

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"bty/internal"
)

// upgradeDocTitle 是升级迁移任务携带迁移指令全文（含目标版本）的附加文档标题。
// 「待安装升级」的查询靠该标题识别这类任务。
const upgradeDocTitle = "升级迁移指令"

// startUpgradeTask 在迁移前备份成功后建迁移任务：任务记录 + 暂存库构建指令文档 + 固定步骤计划。
// 实际的暂存库构建由 LLM 在任务内完成，这里只建任务，不执行任何迁移 SQL；返回任务 ID。
// backup 是升级备份目录，prevExe 是旧二进制的原路径（副本由程序存进 backup），写进文档供人工回退使用。
func startUpgradeTask(v updVersion, workdir, backup, prevExe string, probe internal.SchemaProbe) (string, error) {
	// 库文件缺失或打不开（Kind=="db"）无从迁移，直接中止
	for _, d := range probe.Diffs {
		if d.Kind == "db" {
			return "", fmt.Errorf("升级前数据库结构检查失败: %s: %s", d.DB, d.Detail)
		}
	}
	// 只给确实有结构差异的库建暂存库步骤，两库独立
	dbs := migrateDBs(probe)
	if len(dbs) == 0 {
		return "", fmt.Errorf("升级前数据库结构检查未发现待迁移的库")
	}
	// 任务归属键要求 workdir 真实存在；该用户还没开过会话时目录可能尚未创建
	if err := os.MkdirAll(workdir, 0o755); err != nil {
		return "", fmt.Errorf("创建用户目录失败: %w", err)
	}
	desc := "新版本 " + v.Version + " 内置 DDL 与当前库结构不一致，需按附加文档构建暂存库（<库名>.new）" +
		"并搬入数据；完成后告知用户到设置页重新点击升级。" +
		"执行要求：严格按任务计划直接执行，不做环境调研、不另写新计划。"
	cons := "唯一信息源：本任务附加文档 + 库的 sqlite_master/PRAGMA 实际输出；" +
		"不要读服务日志、查进程、探测环境，不要另写计划。" +
		"主库全程只读，禁止任何写操作；禁止安装或替换二进制；" +
		"禁止重启或停止服务；禁止调用任何升级接口；禁止触碰备份目录。" +
		"允许中途停下的仅三类情形：工具报错或路径不可访问；暂存库或清单文件已存在（文档第 1 条）；" +
		"值无法转换、字段消失/新增/类型变化且原因无法确认（文档第 5 条）；" +
		"暂存库半成品由程序在下次点击升级时清理，不要手工删除或修补。" +
		"停下时不要绕路试别的办法，且必须明确告知用户三件事：卡在哪一步的哪一项、实际现象（报错原文、" +
		"涉及的表/列/值）、需要用户做什么（如提供 bty 源码或相关代码片段、联系管理员确认），" +
		"写进步骤 result 并同样回给用户；" +
		"除这三类情形外一律不得中途停下等待指示：校验未通过先在本步内查明原因修好再继续，" +
		"手段选型、表结构差异的解释自行处理并在 result 说明。" +
		"每步在 result 里如实汇报；上下文丢失先用 task_get 恢复。"
	// 升级任务描述本身要求按计划直接执行、不得停下请示，故为自动推进
	taskID, err := tasksStore.CreateTask(workdir, "数据库迁移："+v.Version, desc, cons, true, true)
	if err != nil {
		return "", fmt.Errorf("创建升级任务失败: %w", err)
	}
	// 清理历史遗留的未终态升级任务，避免僵尸任务顶住升级提示（latestPendingUpgrade 只看最新一条）
	if err := purgeStaleUpgradeTasks(taskID); err != nil {
		return "", fmt.Errorf("清理旧升级任务失败: %w", err)
	}
	// 期望 DDL 直接用候选二进制 probe 输出的那份：指令与 promote 的 guardStaged 比对必须同源，
	// 否则 LLM 建出的暂存库与候选二进制校验的 DDL 会自相矛盾
	ddl, err := upgradeDDL(probe, dbs)
	if err != nil {
		return "", err
	}
	doc := buildUpgradeDoc(upgradeDocHeader(v, dbs), upgradeBackupNote(backup), ddl, dbs,
		upgradeRollbackSection(backup, prevExe))
	if err := tasksStore.WriteDoc(taskID, "", upgradeDocTitle, doc); err != nil {
		return "", fmt.Errorf("写入任务文档失败: %w", err)
	}
	if _, err := tasksStore.Plan(taskID, "", upgradeMigrateSteps(dbs)); err != nil {
		return "", fmt.Errorf("写入任务计划失败: %w", err)
	}
	return taskID, nil
}

// migrateDBs 返回本次需要迁移的库：按主库在前的固定顺序去重探针差异里的库名。
func migrateDBs(probe internal.SchemaProbe) []string {
	need := map[string]bool{}
	for _, d := range probe.Diffs {
		need[d.DB] = true
	}
	dbs := make([]string, 0, len(need))
	for _, name := range []string{"botany.db", "tasks.db"} {
		if need[name] {
			dbs = append(dbs, name)
		}
	}
	return dbs
}

// upgradeDDL 逐库包装候选二进制 probe 输出的期望 DDL（`schema --json` 的 ddls 字段）。
func upgradeDDL(probe internal.SchemaProbe, dbs []string) (string, error) {
	var sb strings.Builder
	for _, name := range dbs {
		ddl := strings.TrimSpace(probe.DDLs[name])
		if ddl == "" {
			return "", fmt.Errorf("候选二进制未返回 %s 的期望 DDL", name)
		}
		sb.WriteString("\n" + name + " 的期望 DDL（内置定义，以此为准）：\n\n" + ddl + "\n")
	}
	return sb.String(), nil
}

// upgradeMigrateSteps 生成迁移任务步骤：每个待迁移库一步建暂存库，最后一步自检并转告用户。
func upgradeMigrateSteps(dbs []string) []map[string]string {
	steps := make([]map[string]string, 0, len(dbs)+1)
	for _, name := range dbs {
		steps = append(steps, map[string]string{
			"title": "构建 " + name + " 暂存 " + name + ".new",
			"description": "按附加文档的指令构建 " + name + ".new：新建空库、按该库的期望 DDL 建出全部对象、" +
				"从只读打开的 " + name + " 搬入数据，并完成文档第 7 条全部校验与清单文件写入。",
			"constraints": name + " 全程只读；校验未全部通过不得写清单文件、不得进入下一步。",
		})
	}
	return append(steps, map[string]string{
		"title": "逐库自检并汇报",
		"description": "逐库复查文档第 7 条校验项；在本步骤 result 里原样写出备份目录绝对路径，" +
			"并说明回退方法在附加文档末尾「人工回退」，由用户自己执行；" +
			"明确告知用户：数据库迁移已完成，暂存库将在新版本重启换库时替换旧库、" +
			"旧库归档进备份目录，请到 设置 → 软件更新 再次点击该版本的升级按钮，" +
			"系统将自动安装新版本并重启。",
		"constraints": "保持现场状态，不要为让复查通过而额外改动暂存库；不要执行回退。",
	})
}

// upgradeDocHeader 是迁移指令文档的开头：目标版本、数据目录、待迁移库的路径与操作方式。
func upgradeDocHeader(v updVersion, dbs []string) string {
	var sb strings.Builder
	sb.WriteString("升级迁移指令：\n")
	sb.WriteString("- 目标版本：" + v.Version + "\n")
	sb.WriteString("- 数据目录：" + cf.Path() + "\n")
	for _, name := range dbs {
		sb.WriteString("- " + name + "：" + filepath.Join(cf.Path(), name) +
			" → 暂存：" + filepath.Join(cf.Path(), name+".new") + "\n")
	}
	sb.WriteString("\n本次任务是「另建新库、搬入数据」，不是修改现有库。上面列出的库在整个任务中只读，\n" +
		"禁止对它们执行任何写操作（INSERT/UPDATE/DELETE/DDL 一律禁止）。\n" +
		"数据目录已授权读写；用什么手段操作库由你决定（见第 4 条）。\n" +
		"备份目录不在授权范围，不要访问。\n")
	return sb.String()
}

// upgradeBackupNote 声明备份目录已含旧二进制与两份旧库的一致性副本（建迁移任务前生成）。
func upgradeBackupNote(backup string) string {
	return "\n备份说明：升级备份目录已建好：" + backup +
		"。当前正在运行的二进制与两份旧库的一致性副本已存入该目录（建迁移任务前生成）。" +
		"回退方法见文档末尾「人工回退」。" +
		"该目录不在授权范围，不要访问或核对。\n"
}

// upgradeRollbackSection 把备份目录与人工回退步骤附进任务文档：该目录 LLM 读不到，
// 但收尾必须由它把位置与回退方法转告用户——目录由程序生成，不写出来用户无从得知。
// exe 是旧二进制的原路径，备份目录里存的是它的副本。
func upgradeRollbackSection(backup, exe string) string {
	db := func(name string) string { return filepath.Join(cf.Path(), name) }
	restore := "cp " + filepath.Join(backup, "botany.db") + " " + db("botany.db") + "\n" +
		"   cp " + filepath.Join(backup, "tasks.db") + " " + db("tasks.db") + "\n" +
		"   rm -f " + db("botany.db") + "-wal " + db("botany.db") + "-shm " +
		db("tasks.db") + "-wal " + db("tasks.db") + "-shm\n"
	return "\n备份目录（收尾时必须原样转告用户的绝对路径）：" + backup + "\n" +
		"\n人工回退（由用户自己执行，不要代做）：\n" +
		"前置条件：备份目录里的库副本在建迁移任务前已生成，迁移过程中或换库失败时即可按此回退；换库成功后该目录的库副本会被 .old 覆盖为同一份旧库。\n" +
		"1. 停止服务。\n" +
		"2. 用备份覆盖两个库，并删掉库旁的 -wal/-shm（旧日志回放到新库会损坏数据）：\n" +
		"   " + restore +
		"3. 换回旧二进制并恢复可执行位：\n" +
		"   cp " + filepath.Join(backup, filepath.Base(exe)) + " " + exe + " && chmod 755 " + exe + "\n" +
		"4. 启动服务。\n" +
		"服务起不来时先看数据目录里的 promote-error.log（换库失败的唯一现场记录）；" +
		"若备份目录里没有库副本，改用数据目录里的 <库名>.old 改回主库名（换库成功但启动自检失败的情形）。\n"
}

// buildUpgradeDoc 拼装任务附加文档：header（库路径与操作方式）、backupNote（备份说明）、
// ddlSection（期望 DDL 小节，由调用方渲染）、暂存库构建流程全文、rollbackSection（人工回退方法）。
func buildUpgradeDoc(header, backupNote, ddlSection string, dbs []string, rollbackSection string) string {
	var sb strings.Builder
	sb.WriteString(header)
	sb.WriteString(backupNote)
	sb.WriteString(ddlSection)
	sb.WriteString("\n对下列库依次处理：" + strings.Join(dbs, "、") + "。每库各自走一遍下面第 1～9 步：\n")
	sb.WriteString("停下规则：全文只有三类情形允许中途停下——工具报错或路径不可访问；第 1 条（暂存库或清单文件已存在）；" +
		"第 5 条（值无法转换，或字段消失/新增/类型变化且原因无法确认）。\n" +
		"停下即：不绕路试别的办法、不用 task_next_step 记录失败并推进，并把三件事写进步骤 result 同时回给用户——" +
		"卡在第几步的哪一项、实际现象（报错原文、涉及的表/列/值）、需要用户做什么（如提供 bty 源码或相关代码片段、联系管理员确认）。\n" +
		"除此之外一律不得停下等待指示：校验未通过先在本步内查明原因并修好再继续，手段选型、" +
		"表结构差异的解释由你自行处理并把结论写进 result。\n")
	sb.WriteString(`
1. 若目标 <库名>.new 或 <库名>.new.json 已存在：说明升级前的清理没有生效——不要覆盖、不要删除，按上文「停下规则」停下等用户指示。
2. 新建空库 <库名>.new。
3. 按上方「期望 DDL」把 <库名>.new 建出来。DDL 即权威：其中每个对象（表、索引、触发器、视图）都必须建出，
   定义逐字一致，不得增删改任何对象。建表与建索引/触发器/视图的先后顺序由你决定，只要最终与 DDL 逐条一致；
   触发器会在写数据时改写数据，因此凡 DDL 声明了触发器的表，应在数据搬完并校验通过之后才建触发器，
   或建好后自行确认数据未被改写。
4. 旧库必须以只读方式打开，任何情况下都不得对旧库执行写操作；怎么做到只读由你决定
   （例如 sqlite 工具的 attach 参数强制 ro，或 python 的 file:...?mode=ro）。
   搬数据、转换、校验各步用什么手段（sqlite 工具、python3、临时脚本等）同样由你决定，
   本文只规定最终结果必须满足哪些校验。备份目录不在授权范围，不要访问。
5. 搬数据：把旧库数据搬进 <库名>.new。对 DDL 中每张表 t：
   - 旧库中存在同名表：把公共列（新旧表列名交集）显式列出，按该列清单把旧库行搬进新表；
     新表独有列留空由默认值填充，旧表独有列丢弃。
   - 写入顺序按外键依赖自行求得：外键指向的表先于引用它的表；自引用表先留空再回填。
   - 同名列类型不同必须转换；无法转换的值把现象写进步骤 result 并停下等用户指示。
   - 遇到旧表字段消失、新增或类型变化时，务必先确认原因，不得直接丢弃数据或硬转换：
     最佳办法是去核对 bty 源码里该字段的定义与变更（可请用户提供源码或相关代码片段）；
     若用户不便提供，且仅凭新旧 schema 无法推断出可靠原因，就按「无法转换」处理——
     把差异（表名、列名、旧类型 → 新类型/已消失）写进步骤 result 并停下等用户指示，
     由用户联系管理员确认，不要凭猜测继续搬数据。
     可以推断的情形举例：updated 原为 string、现为 integer，可能是改成用 Unix 时间戳表示时间；
     但即便如此，也仍是请用户协助确认更稳妥。
   - 表有 AUTOINCREMENT：把旧库 sqlite_sequence 中该表行的 seq 值设置到新库 sqlite_sequence
     （无行则取 max(rowid) 兜底）。
   - 旧库中无同名表：跳过（新表保持空表）。
6. 建索引、触发器、视图：定义与 DDL 逐字一致，不得遗漏或改写；这一步只写新库，不读旧库。
7. 校验（全部通过才算完成，且每一项都要看到查询结果，不能只看执行成功）：
   - PRAGMA foreign_key_check 返回空；
   - PRAGMA integrity_check 返回 ok；
   - 逐表比对新旧行数一致（旧库无同名表的跳过）；不一致要在 result 写明原因
     （如旧表多余列含的数据被丢弃）；
   - SELECT name, sql FROM sqlite_master WHERE name NOT LIKE 'sqlite_%' 与期望 DDL 逐条一致；
   - 逐列核对存储类型与新 DDL 声明一致（数值型列不得残留文本值，可用 typeof() 统计）。
8. 验收以第 7 条的校验结论为唯一依据，各项全过即完成。不要反复开关库，不要手工删改任何文件。
9. 写清单文件 <库名>.new.json —— 这是本库的就绪开关，只有第 7 条校验全部通过后才写，
   不得在建库、搬数据的过程中提前写：清单一旦存在，下次启动 promote 就会把 <库名>.new 换上主库
   （此时换库前的结构比对只比 schema、不比数据，搬了一半的库会被当成成品换上；
   而没有清单的 .new 会被当作半成品归档成 .rejected-<时间戳>，绝不会被换上）。
   内容恰好为：
   {"version":"<目标版本>","group":"agent","db":"<库名>","built_at":"<当前时刻 RFC3339>"}
   version 必须逐字使用上面的目标版本。
`)
	sb.WriteString(rollbackSection)
	return sb.String()
}

// purgeStaleUpgradeTasks 把历史遗留的未终态升级任务置为废弃：按迁移指令文档或任务标题识别，
// 排除本次新建的任务。不物理删除，保留审计痕迹。
func purgeStaleUpgradeTasks(current string) error {
	const q = `UPDATE tasks SET status='abandoned', status_reason='被新版本升级取代', updated=?
		WHERE status NOT IN ('done', 'abandoned') AND task_id != ?
		  AND (task_id IN (SELECT task_id FROM task_docs WHERE title = ?) OR title LIKE ?)`
	_, err := tasksStore.DB().Exec(q, time.Now().Unix(), current, upgradeDocTitle, "数据库迁移：%")
	return err
}

// latestPendingUpgrade 返回最近一个仍未结束的升级迁移任务；无此类任务返回 nil。
// 版本号取自任务附件文档。
func latestPendingUpgrade() (*pendingUpgrade, error) {
	const q = `SELECT t.task_id, d.content FROM tasks t JOIN task_docs d ON d.task_id = t.task_id
		WHERE d.title = ? AND t.status NOT IN ('done', 'abandoned')
		ORDER BY t.created DESC, t.rowid DESC LIMIT 1`
	var taskID, content string
	err := tasksStore.DB().QueryRow(q, upgradeDocTitle).Scan(&taskID, &content)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &pendingUpgrade{Pending: true, Version: docTargetVersion(content), TaskID: taskID}, nil
}

// docTargetVersion 从迁移指令文档中取「- 目标版本：X」行的版本号，取不到返回空串。
func docTargetVersion(content string) string {
	for line := range strings.SplitSeq(content, "\n") {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "- 目标版本："); ok {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
