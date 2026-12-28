package internal

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"bty/assets"

	"go.xrfang.cn/act"
)

// 本文件是升级换库崩溃点的演练夹具：用真实的 PromoteStaged / FinishUpgrade 走一遍
// 三种落盘形态、两道半成品门，以及 .new-journal 残留的清理路径。

// drillTasksFS 返回 tasks.db 的建库 DDL 来源。
func drillTasksFS(t *testing.T) fs.FS {
	t.Helper()
	sub, err := fs.Sub(assets.Schema, "schema/tasks")
	act.Assert(err)
	return sub
}

// drillMakeDB 在 path 建一个与内置 DDL 零差异的库（结构与运行期建库同源）。
func drillMakeDB(t *testing.T, path string, fsys fs.FS) {
	t.Helper()
	db, err := openDBAt(path, fsys)
	act.Assert(err)
	act.Assert(db.Close())
}

// drillWriteManifest 写暂存库清单（promote 只读 version 字段）。
func drillWriteManifest(t *testing.T, dbPath, version string) {
	t.Helper()
	b, err := json.Marshal(StagedFile{Version: version, Group: "serve", DB: filepath.Base(dbPath)})
	act.Assert(err)
	act.Assert(os.WriteFile(stagedManifestPath(dbPath), b, 0o644))
}

// drillHash 返回文件内容摘要，用于判定主库是否被动过。
func drillHash(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	act.Assert(err)
	sum := sha256.Sum256(b)
	return string(sum[:])
}

// drillMark 给库打一个内容标记：两个零差异库的字节可能完全相同，只能靠标记区分"换没换"。
func drillMark(t *testing.T, path string, v int) {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	act.Assert(err)
	defer db.Close()
	_, err = db.Exec(fmt.Sprintf("PRAGMA user_version=%d", v))
	act.Assert(err)
}

// drillMarked 读回库的内容标记。
func drillMarked(t *testing.T, path string) int {
	t.Helper()
	db, err := sql.Open("sqlite", path)
	act.Assert(err)
	defer db.Close()
	var v int
	act.Assert(db.QueryRow("PRAGMA user_version").Scan(&v))
	return v
}

// drillReadOnlyErr 以只读方式打开并做一次真实读取（热日志只有读时才触发恢复）。
func drillReadOnlyErr(t *testing.T, path string) error {
	t.Helper()
	db, err := openReadOnly(path)
	if err != nil {
		return err
	}
	defer db.Close()
	var n int
	return db.QueryRow("SELECT count(*) FROM sqlite_master").Scan(&n)
}

// drillExists 报告文件是否存在。
func drillExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// drillPrepare 造一个「服务此刻应能正常启动」的数据目录：两库零差异。
func drillPrepare(t *testing.T) string {
	t.Helper()
	w := t.TempDir()
	drillMakeDB(t, filepath.Join(w, "botany.db"), &schemaFS{group: "serve"})
	drillMakeDB(t, filepath.Join(w, "tasks.db"), drillTasksFS(t))
	return w
}

// TestPromoteCrashBeforeOldRename 崩在「旧库改名 .old」之前：主库仍是旧库、.new 与清单都在。
// 下次启动应把整轮替换重做一遍。
func TestPromoteCrashBeforeOldRename(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	drillMark(t, main, 1)
	drillMakeDB(t, newPath, &schemaFS{group: "serve"})
	drillMark(t, newPath, 2)
	drillWriteManifest(t, newPath, Version())

	act.Assert(PromoteStaged(w, "serve"))

	if drillMarked(t, main) != 2 {
		t.Fatal("主库应已换成暂存库")
	}
	if !drillExists(main + previousSuffix) {
		t.Fatal("被换下的旧库应留在 .old")
	}
	if drillExists(newPath) || drillExists(stagedManifestPath(newPath)) {
		t.Fatal("暂存库与清单应随替换一起清掉")
	}
}

// TestPromoteCrashInsideReplaceDB 崩在「旧库已改名 .old、新库还没就位」之间：主库名缺失。
// 下次启动必须先恢复 .old，再把同一份暂存库换上。
func TestPromoteCrashInsideReplaceDB(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	old := main + previousSuffix
	// 造现场：旧库已在 .old 名下，主库名不存在
	act.Assert(os.Rename(main, old))
	drillMark(t, old, 1)
	drillMakeDB(t, newPath, &schemaFS{group: "serve"})
	drillMark(t, newPath, 2)
	drillWriteManifest(t, newPath, Version())

	act.Assert(PromoteStaged(w, "serve"))

	if !drillExists(main) {
		t.Fatal("主库名应重新有库文件")
	}
	if drillMarked(t, main) != 2 {
		t.Fatal("主库应是新库，而不是恢复回来的旧库")
	}
	if !drillExists(old) || drillMarked(t, old) != 1 {
		t.Fatal("换下的旧库应是原来那份")
	}
	if drillExists(newPath) {
		t.Fatal("暂存库应已换入主库名")
	}
}

// TestPromoteCrashAfterRename 崩在「新库已就位、清单还没删」之间：主库已是新库。
// 下次启动不得再动主库（既不能再换一次，也不能回滚）。
func TestPromoteCrashAfterRename(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	// 造现场：新库已换入主库名、.old 是旧库、清单还留着
	act.Assert(os.Rename(main, main+previousSuffix))
	drillMakeDB(t, main, &schemaFS{group: "serve"})
	drillWriteManifest(t, newPath, Version())
	mainHash := drillHash(t, main)
	oldHash := drillHash(t, main+previousSuffix)

	act.Assert(PromoteStaged(w, "serve"))

	if drillHash(t, main) != mainHash {
		t.Fatal("主库已是新库，不得再替换")
	}
	if drillHash(t, main+previousSuffix) != oldHash {
		t.Fatal(".old 是上一次换下的旧库，不得改动")
	}
}

// TestPromoteHalfProduct 半成品门：.new 在但没有清单，应被清掉且主库不动。
func TestPromoteHalfProduct(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	before := drillHash(t, main)
	// 迁移崩在半路：.new 建了一半、没有清单
	act.Assert(os.WriteFile(newPath, []byte("half"), 0o644))

	act.Assert(PromoteStaged(w, "serve"))

	if drillExists(newPath) {
		t.Fatal("无清单的 .new 应按半成品清理")
	}
	if drillHash(t, main) != before {
		t.Fatal("半成品不得触发换库")
	}
}

// TestPromoteStaleStaged 结构对不上的 .new（清单正常）：对本二进制永久无效，
// 应就地清理（主库不动），下次点升级从 0 重新迁移。
func TestPromoteStaleStaged(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	before := drillHash(t, main)
	// 清单正常，但库结构是老版本（缺 disabled 列）
	db, err := sql.Open("sqlite", newPath)
	act.Assert(err)
	_, err = db.Exec(oldConfigDDL)
	act.Assert(err)
	act.Assert(db.Close())
	drillWriteManifest(t, newPath, Version())

	act.Assert(PromoteStaged(w, "serve"))

	if drillHash(t, main) != before {
		t.Fatal("结构不一致的暂存库不得换入")
	}
	if drillExists(newPath) || drillExists(stagedManifestPath(newPath)) {
		t.Fatal("过时暂存库应被清理，避免每次启动都报结构不一致")
	}
}

// TestFinishUpgradeArchive FinishUpgrade 归档后的内容与手册路径逐字一致。
func TestFinishUpgradeArchive(t *testing.T) {
	w := drillPrepare(t)
	main := filepath.Join(w, "botany.db")
	newPath := main + stagedSuffix
	// 两库都迁移过才有两份 .old 可归档
	tasks := filepath.Join(w, "tasks.db")
	drillMakeDB(t, newPath, &schemaFS{group: "serve"})
	drillWriteManifest(t, newPath, Version())
	drillMakeDB(t, tasks+stagedSuffix, drillTasksFS(t))
	drillWriteManifest(t, tasks+stagedSuffix, Version())

	act.Assert(PromoteStaged(w, "serve"))

	wantDir := filepath.Join(w, "backup", "pre-upgrade")
	if got := UpgradeBackupPath(w); got != wantDir {
		t.Fatalf("备份目录应为 %s，得到 %s", wantDir, got)
	}
	if !drillRenameAcrossDirs(t) {
		t.Skip("本环境不支持跨目录 rename（沙箱返回 EXDEV），归档落盘改由真入口演练核对")
	}
	upgraded, dbChanged := FinishUpgrade(w, "serve")
	if !upgraded || !dbChanged {
		t.Fatalf("归档了 .old 应返回 (true, true)，得到 (%v, %v)", upgraded, dbChanged)
	}
	for _, name := range []string{"botany.db", "tasks.db"} {
		if !drillExists(filepath.Join(wantDir, name)) {
			t.Fatalf("%s 应归档到 %s", name, wantDir)
		}
		if drillExists(filepath.Join(w, name+previousSuffix)) {
			t.Fatalf("%s.old 归档后不应留在数据目录", name)
		}
	}
}

// TestFinishUpgradeNoOld 崩溃点③之后的常态启动：没有 .old 时归档必须静默跳过。
func TestFinishUpgradeNoOld(t *testing.T) {
	w := drillPrepare(t)
	upgraded, dbChanged := FinishUpgrade(w, "serve")
	if upgraded || dbChanged {
		t.Fatalf("无 .old 无标记不应报告升级，得到 (%v, %v)", upgraded, dbChanged)
	}
	if drillExists(filepath.Join(UpgradeBackupPath(w), "botany.db")) {
		t.Fatal("没有 .old 时不应产生库副本")
	}
}

// TestFinishUpgradeBinaryOnly 无库结构变更的升级：无 .old 但升级标记版本与当前二进制
// 一致时，写二进制-only 手册并报告升级发生但未动库。
func TestFinishUpgradeBinaryOnly(t *testing.T) {
	w := drillPrepare(t)
	dir := UpgradeBackupPath(w)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	marker := fmt.Sprintf(`{"version":%q}`, Version())
	if err := os.WriteFile(filepath.Join(dir, upgradeMarker), []byte(marker), 0o644); err != nil {
		t.Fatal(err)
	}
	upgraded, dbChanged := FinishUpgrade(w, "serve")
	if !upgraded || dbChanged {
		t.Fatalf("二进制-only 升级应返回 (true, false)，得到 (%v, %v)", upgraded, dbChanged)
	}
	if _, err := os.Stat(filepath.Join(dir, rollbackNote)); err != nil {
		t.Fatal("二进制-only 升级应写 rollback.md")
	}
	if drillExists(filepath.Join(dir, upgradeMarker)) {
		t.Fatal("升级标记消费后应删除")
	}
}

// drillRenameAcrossDirs 探测本环境是否支持跨目录 rename：沙箱内文件跨目录 rename
// 会返回 EXDEV（目录可以），演练据此决定是否跳过归档落盘断言。
func drillRenameAcrossDirs(t *testing.T) bool {
	t.Helper()
	root := t.TempDir()
	src := filepath.Join(root, "probe")
	dst := filepath.Join(root, "sub")
	act.Assert(os.MkdirAll(dst, 0o755))
	act.Assert(os.WriteFile(src, []byte("x"), 0o644))
	err := os.Rename(src, filepath.Join(dst, "probe"))
	if err != nil && strings.Contains(err.Error(), "cross-device") {
		return false
	}
	act.Assert(err)
	return true
}

// TestPromoteCleanupHotJournal 硬杀造出 .new-journal：只读打开必须当场失败，
// 清理函数必须连 -journal 一起删掉（否则残留日志页会被当成库内容）。
func TestPromoteCleanupHotJournal(t *testing.T) {
	if os.Getenv("BTY_DRILL_JOURNAL_CHILD") == "1" {
		drillJournalChild(os.Getenv("BTY_DRILL_JOURNAL_DB"))
		return
	}
	w := drillPrepare(t)
	newPath := filepath.Join(w, "botany.db"+stagedSuffix)
	child := exec.Command(os.Args[0], "-test.run=TestPromoteCleanupHotJournal")
	child.Env = append(os.Environ(), "BTY_DRILL_JOURNAL_CHILD=1", "BTY_DRILL_JOURNAL_DB="+newPath)
	out, err := child.StdoutPipe()
	act.Assert(err)
	act.Assert(child.Start())
	buf := make([]byte, len("READY\n"))
	_, err = io.ReadFull(out, buf)
	act.Assert(err)
	if strings.TrimSpace(string(buf)) != "READY" {
		t.Fatalf("子进程未进入事务中：%q", buf)
	}
	act.Assert(child.Process.Kill()) // 硬杀：不给 SQLite 任何收尾机会
	_ = child.Wait()

	journal := newPath + "-journal"
	if !drillExists(journal) {
		t.Fatal("硬杀后应留下 .new-journal 残留")
	}
	if err := drillReadOnlyErr(t, newPath); err == nil {
		t.Fatal("有热日志时只读访问应失败")
	} else if !strings.Contains(err.Error(), "readonly") || !strings.Contains(err.Error(), "(776)") {
		// 776 即 SQLITE_READONLY_ROLLBACK（驱动只回扩展码，不回符号名）
		t.Fatalf("应报 SQLITE_READONLY_ROLLBACK，得到 %v", err)
	}
	removeStagedFile(newPath)
	for _, p := range []string{newPath, journal, newPath + "-wal", newPath + "-shm"} {
		if drillExists(p) {
			t.Fatalf("%s 应被清理", p)
		}
	}
}

// drillJournalChild 在子进程里开一个写事务写到一半就等父进程硬杀。
func drillJournalChild(path string) {
	db, err := sql.Open("sqlite", path)
	if err != nil {
		os.Exit(3)
	}
	conn, err := db.Conn(context.Background())
	if err != nil {
		os.Exit(3)
	}
	for _, q := range []string{
		"PRAGMA journal_mode=DELETE", // 回滚日志模式：中途被硬杀才会留下 -journal
		"PRAGMA cache_size=1",        // 缓存极小，事务未提交就把页刷进库文件
		"CREATE TABLE t (x BLOB)",
		"BEGIN",
	} {
		if _, err := conn.ExecContext(context.Background(), q); err != nil {
			os.Exit(3)
		}
	}
	for range 200 {
		if _, err := conn.ExecContext(context.Background(), "INSERT INTO t (x) VALUES (randomblob(4096))"); err != nil {
			os.Exit(3)
		}
	}
	os.Stdout.WriteString("READY\n")
	time.Sleep(time.Hour) // 等父进程 kill -9
}
