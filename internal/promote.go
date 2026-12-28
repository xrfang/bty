package internal

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/yal"
)

// 替换用的文件名约定：.new 是候选库，.old 是刚被换下来的旧库（启动自检通过后归档到 backup/pre-upgrade/）。
const (
	stagedSuffix      = ".new"
	previousSuffix    = ".old"
	promoteErrLog     = "promote-error.log"
	rollbackNote      = "rollback.md"
	upgradeBackupDir  = "backup"
	upgradeBackupLeaf = "pre-upgrade"
	upgradeMarker     = "upgrade.json" // PreUpgradeBackup 落的升级标记，FinishUpgrade 消费后删除
	promoteTraceLog   = "promote-trace.log"
)

// UpgradeBackupPath 返回升级备份目录：固定路径、同名覆盖，恒一份。
func UpgradeBackupPath(workDir string) string {
	return filepath.Join(workDir, upgradeBackupDir, upgradeBackupLeaf)
}

// promoteCandidate 是一个通过版本与护栏判定、等待 rename 的暂存库。
type promoteCandidate struct {
	target stagedTarget
	main   string // 主库路径
	old    string // 旧库临时名
}

// promoteTracef 向数据目录下的 promote-trace.log 追加一行带时间戳的结论记录。
// PromoteStaged 先于日志系统初始化执行，此处落盘不依赖 yal；写失败静默忽略——
// 本函数是诊断性增强，绝不影响 promote 主流程。
func promoteTracef(dir, format string, args ...any) {
	f, err := os.OpenFile(filepath.Join(dir, promoteTraceLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return
	}
	defer f.Close()
	fmt.Fprintf(f, time.Now().Format(time.RFC3339)+" "+format+"\n", args...)
}

// PromoteStaged 在服务启动最早期把 workDir 下的 <库名>.new 换为主库。
// 无暂存库立即返回；暂存库版本更高时保留不动、更低时清理，相同（或无从判断）才替换。
// 护栏：当前二进制自身 DDL 对暂存库只读比对必须零差异；结构差异即过时产物，就地清理后继续用旧库。
func PromoteStaged(workDir, group string) error {
	if group == "" {
		return nil
	}
	targets := stagedTargets(group)
	for _, t := range targets {
		recoverInterrupted(filepath.Join(workDir, t.name))
	}
	var cands []promoteCandidate
	for _, t := range targets {
		ok, err := selectStaged(t, workDir)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		main := filepath.Join(workDir, t.name)
		cands = append(cands, promoteCandidate{target: t, main: main, old: main + previousSuffix})
	}
	if len(cands) == 0 {
		return nil
	}
	// 先对所有库跑完护栏再动手：结构差异的暂存库对本二进制永久无效（版本号相同不代表
	// DDL 相同），就地清理并从候选中剔除，其余库照常换装；工具错误则整轮不动、保留现场。
	var live []promoteCandidate
	for _, c := range cands {
		if err := guardStaged(c.target, c.main+stagedSuffix); err != nil {
			var stale staleStagedError
			if !errors.As(err, &stale) {
				LogStaged("promote: 暂存库比对失败，本次不替换 [{{db}}] [{{err}}]",
					"db", c.target.name, "err", err.Error())
				return nil
			}
			LogStaged("promote: 暂存库结构与当前二进制 DDL 不一致，按过时产物清理 [{{db}}] [{{err}}]",
				"db", c.target.name, "err", stale.summary)
			promoteTracef(workDir, "promote: 暂存库结构与当前二进制 DDL 不一致，按过时产物清理 [%s] [%s]", c.target.name, stale.summary)
			removeStagedFile(c.main + stagedSuffix)
			continue
		}
		live = append(live, c)
	}
	if len(live) == 0 {
		return nil
	}
	return applyStaged(workDir, live)
}

// selectStaged 判定单个库是否要替换：无 .new 不做事；版本更高留待新版本。
// 版本更低不据此清理：版本号落后不代表 DDL 不兼容（跳版本升级时暂存库可能仍与
// 当前二进制一致），是否过时交给 guardStaged 的结构比对判定。
func selectStaged(t stagedTarget, workDir string) (bool, error) {
	newPath := filepath.Join(workDir, t.name+stagedSuffix)
	if _, err := os.Stat(newPath); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("检查暂存库失败: %w", err)
	}
	// 清单缺失/不可解析不一定是半成品（也可能是迁移工具写坏了清单）：不再销毁现场，
	// 整体归档保留原始清单与库文件，本库继续用旧库。
	if readStagedVersion(newPath) == "" {
		reason, raw := stagedRejectReason(newPath)
		LogStaged("promote: 暂存库清单不可用，归档保留现场 [{{db}}] [{{reason}}]", "db", t.name, "reason", reason)
		promoteTracef(workDir, "promote: 暂存库清单不可用，归档保留现场 [%s] [%s] 清单内容: %s", t.name, reason, raw)
		archiveRejectedStaged(newPath)
		return false, nil
	}
	if stagedVersionRank(newPath+".json") == 1 {
		LogStaged("promote: 暂存库版本高于当前二进制，保留待新版本启动 [{{db}}]", "db", t.name)
		promoteTracef(workDir, "promote: 暂存库版本高于当前二进制，保留待新版本启动 [%s]", t.name)
		return false, nil
	}
	return true, nil
}

// stagedVersionRank 比较暂存库清单里的版本与当前二进制版本：1=更新，-1=更旧，0=相同或无从判断。
func stagedVersionRank(manifest string) int {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return 0
	}
	var f StagedFile
	if json.Unmarshal(b, &f) != nil || f.Version == "" {
		return 0
	}
	cur, was := VersionRank(Version()), VersionRank(f.Version)
	switch {
	case cur == 0 || was == 0 || cur == was:
		return 0
	case was > cur:
		return 1
	}
	return -1
}

// recoverInterrupted 收拾上次替换中断的现场：主库已被改名而新库没换上，就把旧库改回来。
// 此刻 .old 是老库的唯一副本：不得改从备份目录找回。
func recoverInterrupted(main string) {
	if _, err := os.Stat(main); err == nil {
		return
	}
	old := main + previousSuffix
	if _, err := os.Stat(old); err != nil {
		return
	}
	if err := os.Rename(old, main); err != nil {
		LogStaged("promote: 恢复中断替换的旧库失败 [{{db}}] [{{err}}]", "db", main, "err", err.Error())
		return
	}
	LogStaged("promote: 已恢复上次中断替换的旧库 [{{db}}]", "db", main)
}

// staleStagedError 表示暂存库结构与当前二进制 DDL 存在差异：该 .new 不可能被本二进制
// 换上（版本号相同不代表 DDL 相同，本地重编译即可造成），属于永久无效的过时产物。
type staleStagedError struct{ summary string }

func (e staleStagedError) Error() string { return e.summary }

// guardStaged 用当前二进制自身 DDL 只读比对暂存库；结构差异返回 staleStagedError，
// 打不开库等工具错误返回普通 error（可能是暂时性问题，不得据此销毁暂存库）。
func guardStaged(t stagedTarget, newPath string) error {
	db, err := openReadOnly(newPath)
	if err != nil {
		return err
	}
	defer db.Close()
	diffs, err := t.diff(db)
	if err != nil {
		return fmt.Errorf("比对暂存库结构失败: %w", err)
	}
	if len(diffs) > 0 {
		return staleStagedError{summary: DiffSummary(diffs)}
	}
	return nil
}

// applyStaged 依次替换每个库；任一库失败按逆序回滚已替换的库，并写 promote-error.log。
// 调用方据此判定启动失败：宁可服务起不来，也不能带着半新半旧的库继续跑。
func applyStaged(workDir string, cands []promoteCandidate) error {
	var done []promoteCandidate
	for _, c := range cands {
		if err := replaceDB(c); err != nil {
			rollbackStaged(done)
			writePromoteError(workDir, err, done)
			return fmt.Errorf("替换数据库失败（旧库保持不变）: %w", err)
		}
		done = append(done, c)
	}
	for _, c := range done {
		LogStaged("promote: 已换上暂存库 [{{db}}]", "db", c.main)
		promoteTracef(workDir, "promote: 已换上暂存库 [%s]", filepath.Base(c.main))
	}
	return nil
}

// replaceDB 完成单库替换：旧库 WAL 落盘 → 旧库改名 .old → 暂存库改名为主库 → 目录 fsync。
func replaceDB(c promoteCandidate) (err error) {
	defer act.Catch(&err)
	act.Assert(checkpointDB(c.main))
	if err := syncFile(c.main + stagedSuffix); err != nil {
		act.Assert(fmt.Errorf("暂存库落盘失败: %w", err))
	}
	// 先把旧库挪开再挪入新库：主库名在任何瞬间都指向一个完整的库
	if err := os.Rename(c.main, c.old); err != nil {
		return fmt.Errorf("旧库改名失败: %w", err)
	}
	// 旧库的 -wal/-shm 是旧主文件名下的残留，绝不能留给新库回放
	removeWAL(c.main)
	if err := os.Rename(c.main+stagedSuffix, c.main); err != nil {
		if rb := os.Rename(c.old, c.main); rb != nil {
			return fmt.Errorf("暂存库改名失败: %w（旧库回退也失败: %v）", err, rb)
		}
		return fmt.Errorf("暂存库改名失败: %w", err)
	}
	// 已替换成功，暂存库清单与报告不再对应任何 .new，随替换一起清掉
	removeStagedFile(c.main + stagedSuffix)
	act.Assert(syncDir(filepath.Dir(c.main)))
	return nil
}

// rollbackStaged 逆序退回旧库：新库改回 .new，旧库改回主库名，下次启动可重试同一份暂存库。
func rollbackStaged(done []promoteCandidate) {
	for _, c := range slices.Backward(done) {

		if err := os.Rename(c.main, c.main+stagedSuffix); err != nil {
			LogStaged("promote: 回滚暂存库改名失败 [{{db}}] [{{err}}]", "db", c.main, "err", err.Error())
			continue
		}
		if err := os.Rename(c.old, c.main); err != nil {
			LogStaged("promote: 回滚旧库改名失败 [{{db}}] [{{err}}]", "db", c.main, "err", err.Error())
		}
	}
}

// checkpointDB 把旧库 WAL 合回主文件并关库：未 checkpoint 的页只在 -wal 里，
// rename 搬不走它们，新库继承旧 -wal 就是直接损坏。库不存在时无事可做。
func checkpointDB(main string) (err error) {
	defer act.Catch(&err)
	if _, err := os.Stat(main); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		act.Assert(err)
	}
	abs := act.Ensure(filepath.Abs(main)).Get[string](0)
	dsn := (&url.URL{Scheme: "file", Path: abs, RawQuery: "mode=rw"}).String()
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		act.Assert(fmt.Errorf("打开旧库失败: %w", err))
	}
	db.SetMaxOpenConns(1)
	if _, err := db.Exec("PRAGMA wal_checkpoint(TRUNCATE)"); err != nil {
		db.Close()
		act.Assert(fmt.Errorf("旧库 WAL 落盘失败: %w", err))
	}
	if err := db.Close(); err != nil {
		act.Assert(fmt.Errorf("关闭旧库失败: %w", err))
	}
	removeWAL(main)
	return nil
}

// removeWAL 清理主库名下的 -wal/-shm：它们的归属是刚被换走的那个库文件。
func removeWAL(path string) {
	for _, p := range []string{path + "-wal", path + "-shm"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, fs.ErrNotExist) {
			LogStaged("promote: 清理残留日志失败 [{{path}}] [{{err}}]", "path", p, "err", err.Error())
		}
	}
}

// syncFile 在 rename 前把内容刷盘：崩溃时不能出现「目录项已换、内容还在页缓存」。
func syncFile(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// syncDir 刷目录项，保证 rename 结果在崩溃后仍可见。
func syncDir(dir string) error {
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer f.Close()
	return f.Sync()
}

// writePromoteError 记录替换失败现场：此时进程起不来，日志系统尚未可用，只能靠文件留证。
func writePromoteError(workDir string, cause error, done []promoteCandidate) {
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%s] 数据库替换失败: %v\n", time.Now().Format(time.RFC3339), cause)
	for _, c := range done {
		fmt.Fprintf(&sb, "  已回滚: %s（旧库 %s）\n", c.main, c.old)
	}
	fmt.Fprintf(&sb, "  数据目录: %s\n", workDir)
	f, err := os.OpenFile(filepath.Join(workDir, promoteErrLog), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		LogStaged("promote: 写失败记录失败 [{{err}}]", "err", err.Error())
		return
	}
	defer f.Close()
	if _, err := f.WriteString(sb.String()); err != nil {
		LogStaged("promote: 写失败记录失败 [{{err}}]", "err", err.Error())
	}
}

// FinishUpgrade 在启动自检全部通过后调用：把换下来的 .old 归档进升级备份目录，
// 让 <workDir>/backup/pre-upgrade/<库名> 这个固定路径恒为最近一次升级前的库副本。
// 返回 (是否发生升级, 是否动了库)。判定依据：
//   - 归档了 .old：升级且动了库；
//   - 无 .old 但升级标记版本与当前二进制一致：升级但未动库（只换了二进制）；
//   - 目录里已有库副本但缺手册：归档后写手册前崩溃的恢复场景，按动了库处理；
//   - 其余（无标记或版本不符）：平常启动无事发生，不建目录、不写文件，避免备份目录
//     mtime 变化让前端把未发生的升级当成新一轮升级成功而弹出提示横幅。
func FinishUpgrade(workDir, group string) (bool, bool) {
	if group == "" {
		return false, false
	}
	targets := stagedTargets(group)
	dir := UpgradeBackupPath(workDir)
	// 有 .old 才需要备份目录；平常启动不建目录，避免 mtime 变化让前端误判新一轮升级
	haveOld := false
	for _, t := range targets {
		if _, err := os.Stat(filepath.Join(workDir, t.name+previousSuffix)); err == nil {
			haveOld = true
			break
		}
	}
	if haveOld {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			LogStaged("promote: 创建升级备份目录失败 [{{dir}}] [{{err}}]", "dir", dir, "err", err.Error())
			return false, false
		}
		// 先把 backup/pre-upgrade 的目录项落盘，再把库搬进去
		if err := syncDir(filepath.Dir(dir)); err != nil {
			LogStaged("promote: 刷新备份上级目录失败 [{{dir}}] [{{err}}]", "dir", dir, "err", err.Error())
		}
	}
	archived := 0
	for _, t := range targets {
		old := filepath.Join(workDir, t.name+previousSuffix)
		bak := filepath.Join(dir, t.name)
		// 目标同名只可能来自上一轮的归档，rename 原子覆盖即可；先 Remove 会造出备份缺失的中间态
		err := os.Rename(old, bak)
		if err == nil {
			archived++
			LogStaged("promote: 已归档升级前的旧库 [{{path}}]", "path", bak)
			continue
		}
		if !errors.Is(err, fs.ErrNotExist) {
			LogStaged("promote: 归档旧库失败 [{{path}}] [{{err}}]", "path", old, "err", err.Error())
		}
	}
	if archived > 0 {
		if err := syncDir(dir); err != nil {
			LogStaged("promote: 刷新备份目录失败 [{{dir}}] [{{err}}]", "dir", dir, "err", err.Error())
		}
		removeUpgradeMarker(dir)
		writeRollbackNote(dir, true)
		return true, true
	}
	// 无 .old 可归档：看升级标记。版本与当前二进制一致说明本轮升级没动库，只换了二进制；
	// 若目录里已有库副本，则是归档后写手册前崩溃的恢复场景，按动了库补写完整手册。
	if markerHit(dir) {
		if hasDBCopy(dir, targets) {
			removeUpgradeMarker(dir)
			writeRollbackNote(dir, true)
			return true, true
		}
		removeUpgradeMarker(dir)
		writeRollbackNote(dir, false)
		return true, false
	}
	// 无标记：目录不存在或为空说明本次启动没有升级发生，什么都不做
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) == 0 {
		return false, false
	}
	for _, e := range entries {
		if e.Name() == rollbackNote {
			return false, false // 手册已在，无需补写，也不动 mtime
		}
	}
	writeRollbackNote(dir, true)
	return true, true
}

// markerHit 报告备份目录里的升级标记是否存在且版本与当前二进制一致。
func markerHit(dir string) bool {
	b, err := os.ReadFile(filepath.Join(dir, upgradeMarker))
	if err != nil {
		return false
	}
	var m struct{ Version string }
	if json.Unmarshal(b, &m) != nil || m.Version == "" {
		return false
	}
	return m.Version == Version()
}

// removeUpgradeMarker 消费升级标记：判定完成后标记不再有意义，留着会干扰下一轮判定。
func removeUpgradeMarker(dir string) {
	if err := os.Remove(filepath.Join(dir, upgradeMarker)); err != nil && !errors.Is(err, fs.ErrNotExist) {
		LogStaged("promote: 删除升级标记失败 [{{err}}]", "err", err.Error())
	}
}

// hasDBCopy 报告备份目录里是否已有任一目标库的副本（崩溃恢复场景的标志）。
func hasDBCopy(dir string, targets []stagedTarget) bool {
	for _, t := range targets {
		if _, err := os.Stat(filepath.Join(dir, t.name)); err == nil {
			return true
		}
	}
	return false
}

// writeRollbackNote 在备份目录写 rollback.md，记录备份内容与人工回退步骤，供升级失败时照做。
// dbChanged 区分两套步骤：动了库需恢复库文件；未动库只需覆盖二进制重启。
func writeRollbackNote(dir string, dbChanged bool) {
	var sb strings.Builder
	if dbChanged {
		sb.WriteString("# 升级回退手册\n\n本目录是最近一次升级前的备份：\n\n")
	} else {
		sb.WriteString("# 升级回退手册\n\n本次升级未执行换库（promote 未替换数据库）；是否变更结构请结合 promote-trace.log 与迁移任务记录核实。本目录仅备份了升级前的旧二进制：\n\n")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		if e.Name() == rollbackNote || e.Name() == upgradeMarker {
			continue
		}
		sb.WriteString("- " + e.Name() + "\n")
	}
	if dbChanged {
		sb.WriteString(`
## 回退步骤

1. 停止服务进程。
2. 把本目录中的 <库名> 覆盖回数据目录同名文件，并删除对应的 -wal / -shm 文件（旧日志页会损坏库）。
3. 把本目录中的旧二进制覆盖回原安装路径。
4. 重新启动服务。

## 补充说明

- 数据目录下的 promote-error.log 记录了升级换库失败的原因，可先查看再决定是否回退。
- 数据目录下的 <库名>.old 是换库过程的中间产物；正常升级完成后它已被归档进本目录，若仍存在说明归档未完成，可直接用它回退。
`)
	} else {
		sb.WriteString(`
## 回退步骤

1. 停止服务进程。
2. 把本目录中的旧二进制覆盖回原安装路径。
3. 重新启动服务。

`)
	}
	if err := os.WriteFile(filepath.Join(dir, rollbackNote), []byte(sb.String()), 0o644); err != nil {
		LogStaged("promote: 写回退手册失败 [{{err}}]", "err", err.Error())
	}
}

// HasStaged 报告 workDir 下是否留有可用的暂存库：本组任一库的 .new 存在且清单含版本。
// 半成品（.new 无清单）不算：它会被 promote 当垃圾清掉，不是待安装的新版本。
func HasStaged(workDir, group string) bool {
	targets := stagedTargets(group)
	for _, t := range targets {
		p := filepath.Join(workDir, t.name+stagedSuffix)
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if readStagedVersion(p) != "" {
			return true
		}
	}
	return false
}

// DiffSummary 把结构差异压成一行，供错误信息与启动自检使用。
func DiffSummary(diffs []SchemaDiffItem) string {
	var parts []string
	for _, d := range diffs {
		parts = append(parts, "["+d.Kind+"] "+d.Name+" "+d.Detail)
	}
	return strings.Join(parts, "；")
}

// LogStaged 记一条暂存库相关日志：构建跑在候选二进制进程里，结论只能落日志与报告文件。
func LogStaged(msg string, kv ...any) { yal.Log(msg, kv...) }
