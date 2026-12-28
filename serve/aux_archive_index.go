package serve

import (
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"bty/assets"
	"bty/internal"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	_ "modernc.org/sqlite"
)

// archiveIndex 是归档索引库 backup_index.db 的连接句柄（与 botany.db / tasks.db 平级）。
// 该库是纯缓存：任何结构不符一律删库重建，绝不阻断启动。
// 测试可将其置 nil，nil 时所有索引 helper 一律 no-op。
var archiveIndex *sql.DB

// archiveIndexPath 返回归档索引库的文件路径：<workDir>/backup_index.db。
func archiveIndexPath() string {
	return filepath.Join(workDir, "backup_index.db")
}

// openArchiveIndex 打开（必要时创建）backup_index.db，应用内置 DDL 并启动后台 WAL 合并循环。
// 连接串参数与 tasks.db 同口径：busy_timeout 让并发写瞬时 BUSY 自愈，_txlock=immediate 避免
// 升级写锁绕开 busy handler，WAL+NORMAL 免去每次 commit 的 fsync，wal_autocheckpoint=0 把
// checkpoint 挪到后台（见 archiveIndexCheckpointLoop）。
// 失败只返回错误，由调用方记日志并保持 archiveIndex=nil——纯缓存，绝不阻断启动。
func openArchiveIndex() (*sql.DB, error) {
	if err := os.MkdirAll(filepath.Dir(archiveIndexPath()), 0755); err != nil {
		return nil, err
	}
	abs, err := filepath.Abs(archiveIndexPath())
	if err != nil {
		return nil, err
	}
	dsn := url.URL{Scheme: "file", Path: abs,
		RawQuery: "_pragma=foreign_keys(1)&_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=synchronous(NORMAL)&_pragma=wal_autocheckpoint=0&_txlock=immediate"}
	db, err := sql.Open("sqlite", dsn.String())
	if err != nil {
		return nil, err
	}
	sub, err := fs.Sub(assets.Schema, "schema/backup_index")
	if err != nil {
		db.Close()
		return nil, err
	}
	if err := dbop.InitTables(db, sub); err != nil {
		db.Close()
		return nil, err
	}
	go archiveIndexCheckpointLoop(db)
	return db, nil
}

// initArchiveIndex 启动时装载 backup_index.db 到全局 archiveIndex。
// 纯缓存：不入 selfupdate/upgrade 的 DB 清单（仍只有 botany.db、tasks.db），重建无数据损失。
// 库文件已存在时先与内置 DDL 比对：有任何差异（含比对失败）即删库重建，绝不报错阻断启动。
// 返回是否发生了重建；任何失败只记日志并让 archiveIndex 保持 nil（纯缓存，helper 自动 no-op）。
func initArchiveIndex() bool {
	defer act.Catch(archiveIndexCatch("init"))
	_, statErr := os.Stat(archiveIndexPath())
	db, err := openArchiveIndex()
	if err != nil {
		logArchiveIndex("archive index open failed", err)
		archiveIndex = nil
		return false
	}
	rebuilt := false
	if statErr == nil {
		diffs, derr := internal.DiffBackupIndexDB(db)
		if derr != nil || len(diffs) > 0 {
			db.Close()
			removeArchiveIndexFiles()
			db, err = openArchiveIndex()
			if err != nil {
				logArchiveIndex("archive index reopen failed", err)
				archiveIndex = nil
				return false
			}
			rebuilt = true
		}
	}
	archiveIndex = db
	return rebuilt
}

// closeArchiveIndex 关闭当前索引连接并置空 archiveIndex；未打开时为 no-op。
// 供测试清理与切换 workDir 时使用，避免全局连接跨测试指向旧库。
func closeArchiveIndex() {
	defer act.Catch(archiveIndexCatch("close"))
	if archiveIndex != nil {
		archiveIndex.Close()
		archiveIndex = nil
	}
}

// removeArchiveIndexFiles 删除索引库主文件及 WAL 伴生文件。
func removeArchiveIndexFiles() {
	defer act.Catch(archiveIndexCatch("remove_files"))
	p := archiveIndexPath()
	for _, f := range []string{p, p + "-wal", p + "-shm"} {
		os.Remove(f)
	}
}

// logArchiveIndex 记一条 archive_index_error 日志；chatlog 未初始化（测试）时静默跳过。
func logArchiveIndex(op string, err error) {
	if chatlog != nil {
		chatlog("archive_index_error", "op", op, "err", err.Error())
	}
}

// archiveIndexCatch 返回 defer act.Catch 用的处理器：兜住 helper 内的 panic，
// 只记日志绝不向调用方传播，也不影响业务主流程。
func archiveIndexCatch(op string) func(error) error {
	return func(err error) error {
		if err != nil {
			logArchiveIndex(op, err)
		}
		return nil
	}
}

// archiveIndexCheckpointLoop 周期性把 WAL 合并回主库（TRUNCATE 顺带回收 WAL 空间）。
// 库关闭后下一次 tick 报错即退出，无需显式停止。
func archiveIndexCheckpointLoop(db *sql.DB) {
	defer act.Catch(archiveIndexCatch("checkpoint_loop"))
	ticker := time.NewTicker(30 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if _, err := db.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
			return
		}
	}
}

// archiveIndexDate 是 dates 表的一行：某用户某日的 size 与 packed 状态。
type archiveIndexDate struct {
	Date   int
	Size   int64
	Packed bool
}

// archiveDateInt 把时间转成本地时区的 yyyymmdd 整数（与归档目录名 <YYYY-MM-DD> 互转）。
func archiveDateInt(t time.Time) int {
	y, m, d := t.In(time.Local).Date()
	return y*10000 + int(m)*100 + d
}

// archiveDateStr 把 yyyymmdd 整数转成本地时区的 "YYYY-MM-DD"（与归档目录名同形）。
func archiveDateStr(n int) string {
	return fmt.Sprintf("%04d-%02d-%02d", n/10000, n/100%100, n%100)
}

// archiveIndexPutSessions 单事务整体替换某用户某日的会话索引行（先删该日行再批量插入）。
func archiveIndexPutSessions(user string, date int, sessions []archiveSession) {
	defer act.Catch(archiveIndexCatch("put_sessions"))
	if archiveIndex == nil {
		return
	}
	tx, err := archiveIndex.Begin()
	if err != nil {
		logArchiveIndex("archive index put sessions begin failed", err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user = ? AND date = ?`, user, date); err != nil {
		logArchiveIndex("archive index put sessions delete failed", err)
		return
	}
	for _, s := range sessions {
		if _, err := tx.Exec(`INSERT OR REPLACE INTO sessions(id, user, date, title) VALUES(?, ?, ?, ?)`,
			s.ID, user, date, s.Title); err != nil {
			logArchiveIndex("archive index put sessions insert failed", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		logArchiveIndex("archive index put sessions commit failed", err)
	}
}

// archiveIndexPutSession 写入单个会话行（按 id 覆盖），供 GC 归档单会话时增量更新索引。
func archiveIndexPutSession(user string, date int, s archiveSession) {
	defer act.Catch(archiveIndexCatch("put_session"))
	if archiveIndex == nil {
		return
	}
	if _, err := archiveIndex.Exec(`INSERT OR REPLACE INTO sessions(id, user, date, title) VALUES(?, ?, ?, ?)`,
		s.ID, user, date, s.Title); err != nil {
		logArchiveIndex("archive index put session failed", err)
	}
}

// archiveIndexDeleteSessions 删除某用户某日指定的会话行（这些 sid 已不在目录中）。
func archiveIndexDeleteSessions(user string, date int, ids []string) {
	defer act.Catch(archiveIndexCatch("delete_sessions"))
	if archiveIndex == nil {
		return
	}
	tx, err := archiveIndex.Begin()
	if err != nil {
		logArchiveIndex("archive index delete sessions begin failed", err)
		return
	}
	defer tx.Rollback()
	for _, id := range ids {
		if _, err := tx.Exec(`DELETE FROM sessions WHERE user = ? AND date = ? AND id = ?`, user, date, id); err != nil {
			logArchiveIndex("archive index delete sessions exec failed", err)
			return
		}
	}
	if err := tx.Commit(); err != nil {
		logArchiveIndex("archive index delete sessions commit failed", err)
	}
}

// archiveIndexAddDayBytes 累加某用户某日的目录字节数；该日已打包（packed=1）时不改动并记日志。
func archiveIndexAddDayBytes(user string, date int, n int64) {
	defer act.Catch(archiveIndexCatch("add_day_bytes"))
	if archiveIndex == nil {
		return
	}
	res, err := archiveIndex.Exec(`INSERT INTO dates(user, date, size, packed) VALUES(?, ?, ?, 0)
		ON CONFLICT(user, date) DO UPDATE SET size = size + excluded.size WHERE packed = 0`,
		user, date, n)
	if err != nil {
		logArchiveIndex("archive index add day bytes failed", err)
		return
	}
	if aff, err := res.RowsAffected(); err == nil && aff == 0 {
		logArchiveIndex("archive index day already packed, skip", fmt.Errorf("user=%s date=%d", user, date))
	}
}

// archiveIndexPutDay 写入或更新某用户某日的 size 与 packed 状态。
func archiveIndexPutDay(user string, date int, size int64, packed bool) {
	defer act.Catch(archiveIndexCatch("put_day"))
	if archiveIndex == nil {
		return
	}
	p := 0
	if packed {
		p = 1
	}
	if _, err := archiveIndex.Exec(`INSERT INTO dates(user, date, size, packed) VALUES(?, ?, ?, ?)
		ON CONFLICT(user, date) DO UPDATE SET size = excluded.size, packed = excluded.packed`,
		user, date, size, p); err != nil {
		logArchiveIndex("archive index put day failed", err)
	}
}

// archiveIndexDropDay 单事务删除某用户某日在 dates 与 sessions 两表的全部行。
func archiveIndexDropDay(user string, date int) {
	defer act.Catch(archiveIndexCatch("drop_day"))
	if archiveIndex == nil {
		return
	}
	tx, err := archiveIndex.Begin()
	if err != nil {
		logArchiveIndex("archive index drop day begin failed", err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dates WHERE user = ? AND date = ?`, user, date); err != nil {
		logArchiveIndex("archive index drop day dates failed", err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user = ? AND date = ?`, user, date); err != nil {
		logArchiveIndex("archive index drop day sessions failed", err)
		return
	}
	if err := tx.Commit(); err != nil {
		logArchiveIndex("archive index drop day commit failed", err)
	}
}

// archiveIndexDropUser 删除某用户在 dates 与 sessions 两表的全部行。
func archiveIndexDropUser(user string) {
	defer act.Catch(archiveIndexCatch("drop_user"))
	if archiveIndex == nil {
		return
	}
	tx, err := archiveIndex.Begin()
	if err != nil {
		logArchiveIndex("archive index drop user begin failed", err)
		return
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`DELETE FROM dates WHERE user = ?`, user); err != nil {
		logArchiveIndex("archive index drop user dates failed", err)
		return
	}
	if _, err := tx.Exec(`DELETE FROM sessions WHERE user = ?`, user); err != nil {
		logArchiveIndex("archive index drop user sessions failed", err)
		return
	}
	if err := tx.Commit(); err != nil {
		logArchiveIndex("archive index drop user commit failed", err)
	}
}

// archiveIndexLoad 读取某用户的全部日期行与按日分组的会话；无索引连接或查询失败返回 nil。
func archiveIndexLoad(user string) ([]archiveIndexDate, map[int][]archiveSession) {
	defer act.Catch(archiveIndexCatch("load"))
	if archiveIndex == nil {
		return nil, nil
	}
	rows, err := archiveIndex.Query(`SELECT date, size, packed FROM dates WHERE user = ? ORDER BY date`, user)
	if err != nil {
		logArchiveIndex("archive index load dates failed", err)
		return nil, nil
	}
	defer rows.Close()
	var dates []archiveIndexDate
	for rows.Next() {
		var d archiveIndexDate
		var packed int
		if err := rows.Scan(&d.Date, &d.Size, &packed); err != nil {
			logArchiveIndex("archive index scan dates failed", err)
			return nil, nil
		}
		d.Packed = packed != 0
		dates = append(dates, d)
	}
	if err := rows.Err(); err != nil {
		logArchiveIndex("archive index iterate dates failed", err)
		return nil, nil
	}
	sessions := map[int][]archiveSession{}
	srows, err := archiveIndex.Query(`SELECT date, id, title FROM sessions WHERE user = ? ORDER BY date, id`, user)
	if err != nil {
		logArchiveIndex("archive index load sessions failed", err)
		return dates, sessions
	}
	defer srows.Close()
	for srows.Next() {
		var date int
		var s archiveSession
		if err := srows.Scan(&date, &s.ID, &s.Title); err != nil {
			logArchiveIndex("archive index scan sessions failed", err)
			return dates, sessions
		}
		sessions[date] = append(sessions[date], s)
	}
	if err := srows.Err(); err != nil {
		logArchiveIndex("archive index iterate sessions failed", err)
	}
	return dates, sessions
}

// archiveIndexSumBytes 返回某用户归档总字节数（SUM(dates.size)）；无索引连接或查询失败返回 ok=false。
func archiveIndexSumBytes(user string) (int64, bool) {
	defer act.Catch(archiveIndexCatch("sum_bytes"))
	if archiveIndex == nil {
		return 0, false
	}
	var total int64
	if err := archiveIndex.QueryRow(`SELECT COALESCE(SUM(size), 0) FROM dates WHERE user = ?`, user).Scan(&total); err != nil {
		logArchiveIndex("archive index sum bytes failed", err)
		return 0, false
	}
	return total, true
}

// archiveIndexRecordMovedSession 在会话移入归档后增量更新索引：读 history.jsonl 取标题、
// 统计会话目录字节数并累加到该日。所有失败只记日志，不影响 GC 主流程。
func archiveIndexRecordMovedSession(login string, date int, dstDir, sid string) {
	defer act.Catch(archiveIndexCatch("record_moved_session"))
	title := ""
	if f, err := os.Open(filepath.Join(dstDir, "history.jsonl")); err == nil {
		title = parseArchiveTitle(f)
		f.Close()
	}
	archiveIndexPutSession(login, date, archiveSession{ID: sid, Title: title})
	archiveIndexAddDayBytes(login, date, archiveDirSize(dstDir))
}

// archiveReconcileRunning 保证对账同一时刻只跑一份（single-flight）：已在跑则后来者直接返回。
var archiveReconcileRunning atomic.Bool

// reconcileArchiveIndex 后台全量对账入口：遍历 <workDir>/archive 下 isValidLogin 的用户目录逐个对账，
// 并清理索引中已无对应目录的孤儿用户行。以文件系统为唯一事实源，任何失败只记日志。
func reconcileArchiveIndex() {
	if !archiveReconcileRunning.CompareAndSwap(false, true) {
		return
	}
	defer archiveReconcileRunning.Store(false)
	defer act.Catch(archiveIndexCatch("reconcile"))
	des, err := os.ReadDir(filepath.Join(workDir, "archive"))
	if err != nil && !os.IsNotExist(err) {
		logArchiveIndex("archive index reconcile read archive dir failed", err)
		return
	}
	valid := make(map[string]bool, len(des))
	for _, ud := range des {
		if !ud.IsDir() || !isValidLogin(ud.Name()) {
			continue
		}
		login := ud.Name()
		valid[login] = true
		reconcileArchiveUser(login)
	}
	for _, user := range archiveIndexUsers() {
		if !valid[user] {
			archiveIndexDropUser(user)
		}
	}
}

// reconcileArchiveUser 对单个用户做文件系统与索引的全量对账：
// 以 full 模式刷新（缺日重建、多日删行、形态/size 不符重扫；未打包日全量重扫会话并整体替换），
// 再清理 dates 表无对应日期的 sessions 孤儿行，最后让内存缓存失效。
func reconcileArchiveUser(login string) {
	defer act.Catch(archiveIndexCatch("reconcile_user"))
	archiveScanEx(login, true)
	archiveIndexDropOrphanSessions(login)
	invalidateArchiveCache(login)
}

// archiveIndexUsers 返回索引中出现过的全部用户（dates 与 sessions 两表并集）。
func archiveIndexUsers() []string {
	defer act.Catch(archiveIndexCatch("users"))
	if archiveIndex == nil {
		return nil
	}
	rows, err := archiveIndex.Query(`SELECT user FROM dates UNION SELECT user FROM sessions`)
	if err != nil {
		logArchiveIndex("archive index list users failed", err)
		return nil
	}
	defer rows.Close()
	var users []string
	for rows.Next() {
		var u string
		if err := rows.Scan(&u); err != nil {
			logArchiveIndex("archive index scan users failed", err)
			return users
		}
		users = append(users, u)
	}
	return users
}

// archiveIndexDropOrphanSessions 删除该用户在 sessions 表里日期无对应 dates 行的孤儿会话行。
func archiveIndexDropOrphanSessions(user string) {
	defer act.Catch(archiveIndexCatch("drop_orphan_sessions"))
	if archiveIndex == nil {
		return
	}
	if _, err := archiveIndex.Exec(`DELETE FROM sessions WHERE user = ?
		AND date NOT IN (SELECT date FROM dates WHERE user = ?)`, user, user); err != nil {
		logArchiveIndex("archive index drop orphan sessions failed", err)
	}
}
