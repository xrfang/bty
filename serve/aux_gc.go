package serve

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

func dataDir(login string, date *time.Time) string {
	archiveDir := filepath.Join(workDir, "archive", login)
	if date == nil {
		return archiveDir
	}
	//注意：date的时区已经被设置为本地
	return filepath.Join(archiveDir, date.Format(time.DateOnly))
}

// ---------- Pack 阶段 ----------

// packArchives 扫描 archive/<login>/<date>/ 目录，
// 将 date ≤ cutoff（unix 秒）的打包为 tar.gz 并删除源目录。
func packArchives() {
	defer act.Catch(nil)
	des, err := os.ReadDir(filepath.Join(workDir, "archive"))
	if err != nil && !os.IsNotExist(err) {
		panic(err)
	}
	for _, ud := range des {
		if !ud.IsDir() {
			continue
		}
		login := ud.Name()
		if !isValidLogin(login) {
			continue
		}
		cutoff := computeCutoffDate(login)
		dateDirs, err := os.ReadDir(dataDir(login, nil))
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			panic(err)
		}
		for _, dd := range dateDirs {
			if !dd.IsDir() {
				continue
			}
			dt, err := time.ParseInLocation(time.DateOnly, dd.Name(), time.Local)
			if err != nil || dt.Unix() > cutoff {
				continue
			}
			packDateDir(login, dd.Name())
		}
	}
}

// computeCutoffDate 返回该用户最早 session 的 created 日期（本地）减一天的零点，unix 秒。
// 表空返回 math.MaxInt64（全打包）。
func computeCutoffDate(login string) int64 {
	rec := dbop.QueryRow(cf.DB(), `SELECT MIN(s.created) AS min_created
	    FROM sessions s JOIN users u ON s.user_id = u.id
	    WHERE u.login = ?`, login)
	if rec == nil || rec["min_created"] == nil {
		return math.MaxInt64
	}
	t := time.Unix(rec.Int("min_created"), 0).Local().AddDate(0, 0, -1)
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location()).Unix()
}

// packDateDir 将 <workdir>/archive/<login>/<date>/ 打包为 <date>.tar.gz，成功后删除源目录。
func packDateDir(login string, date string) {
	dst := dataDir(login, nil)
	src := filepath.Join(dst, date)
	dst = filepath.Join(dst, date+".tar.gz")
	tmp := dst + ".tmp"
	err := func() (err error) {
		defer act.Catch(&err)
		f, err := os.Create(tmp)
		act.Assert(err)
		defer f.Close()
		gw := gzip.NewWriter(f)
		defer func() { act.Assert(gw.Close()) }()
		tw := tar.NewWriter(gw)
		defer func() { act.Assert(tw.Close()) }()
		act.Assert(filepath.WalkDir(src, func(p string, de os.DirEntry, e error) error {
			act.Assert(e)
			if de.IsDir() {
				return nil
			}
			info, err := de.Info()
			act.Assert(err)
			rel, err := filepath.Rel(src, p)
			act.Assert(err)
			act.Assert(tw.WriteHeader(&tar.Header{
				Name:    filepath.ToSlash(filepath.Join(date, rel)),
				Size:    info.Size(),
				Mode:    int64(info.Mode()),
				ModTime: info.ModTime(),
			}))
			f, err := os.Open(p)
			act.Assert(err)
			defer f.Close()
			act.Ensure(io.Copy(tw, f))
			return nil
		}))
		return
	}()
	if err != nil {
		os.Remove(tmp)
		chatlog("pack_error", "login", login, "date", date, "err", err.Error())
		return
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		chatlog("pack_error", "login", login, "date", date, "err", err.Error())
		return
	}
	if dt, perr := time.ParseInLocation(time.DateOnly, date, time.Local); perr == nil {
		if info, serr := os.Stat(dst); serr == nil {
			archiveIndexPutDay(login, archiveDateInt(dt), info.Size(), true)
		}
	}
	os.RemoveAll(src)
	chatlog("pack", "login", login, "date", date)
}

// ---------- GC 阶段 ----------

// gcExpiredSessions 查找 updated 超过 30天 的 session，按 origin 分流：
// 用户会话移到 archive 备份，定时任务执行会话直接删除（只清理、不备份）。
// 活跃 session 跳过。
func gcExpiredSessions() (cnt int) {
	defer act.Catch(nil)
	cutoff := time.Now().Unix() - 30*24*3600
	rows := dbop.Query(cf.DB(), `SELECT id,user_id,created,origin FROM sessions
		WHERE updated<?`, cutoff)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		ct := time.Unix(r.Int("created"), 0).Local()
		if gcOneSession(r.Str("id"), LoginOf(r.Uint("user_id")), ct, r.Str("origin")) {
			cnt++
		}
		return true
	})
	return
}

func gcOneSession(sid string, login string, created time.Time, origin string) (done bool) {
	if IsActive(sid) {
		chatlog("gc_skip", "login", login, "sid", sid, "reason", "active")
		return
	}
	src := SessionDir(login, sid)
	if origin == sessionOriginScheduled {
		// 定时任务执行会话只清理、不备份，避免归档无限累积。
		defer act.Catch(func(err error) error {
			if err != nil {
				chatlog("gc_error: {{e}}", "e", err, "login", login, "sid", sid)
			} else {
				chatlog("gc_delete", "login", login, "sid", sid)
				done = true
			}
			return err
		})
		act.Assert(os.RemoveAll(src))
		dbop.Exec(cf.DB(), `DELETE FROM sessions WHERE id=?`, sid)
		DeleteSessionModel(sid)
		return
	}
	dstParent := dataDir(login, &created)
	defer act.Catch(func(err error) error {
		if err != nil {
			chatlog("gc_error: {{e}}", "e", err, "login", login, "sid", sid)
		} else {
			chatlog("gc_move: {{d}}", "d", dstParent, "login", login, "sid", sid)
			done = true
		}
		return err
	})
	act.Assert(os.MkdirAll(dstParent, 0755))
	dst := filepath.Join(dstParent, sid)
	if err := os.Rename(src, dst); err == nil {
		archiveIndexRecordMovedSession(login, archiveDateInt(created), dst, sid)
	}
	dbop.Exec(cf.DB(), `DELETE FROM sessions WHERE id=?`, sid)
	DeleteSessionModel(sid)
	return
}

func startSessionGC() {
	go func() {
		for {
			gcExpiredSessions()
			gcTokenUsage()
			gcDeviceRows()
			packArchives()
			gcExpiredArchives()
			go reconcileArchiveIndex()
			gcExpiredTasks()
			time.Sleep(time.Hour)
		}
	}()
}

// gcExpiredArchives 按管理员设置的备份数据保留天数清理过期归档。
// 保留天数 0（默认）表示永久保留，不做任何删除；否则按归档日期（目录名/文件名中的 YYYY-MM-DD）
// 删除早于 cutoff 的日期目录或 tar.gz。天数是备份天数；归档按会话日期命名，而会话超过 30 天
// 未活动才会归档，因此按会话日期计算的过期阈值为 N+30 天。
func gcExpiredArchives() {
	days := archiveRetentionDays()
	if days <= 0 {
		return
	}
	defer act.Catch(nil)
	// 防止极端大值叠加 30 后导致日期运算溢出（上限相当于 1 万年，实际等同永久保留）。
	if days > 3650000 {
		days = 3650000
	}
	now := time.Now().Local()
	cutoff := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.Local).AddDate(0, 0, -(days + 30))
	des, err := os.ReadDir(filepath.Join(workDir, "archive"))
	if err != nil {
		if !os.IsNotExist(err) {
			panic(err)
		}
		return
	}
	for _, ud := range des {
		if !ud.IsDir() {
			continue
		}
		login := ud.Name()
		if !isValidLogin(login) {
			continue
		}
		root := dataDir(login, nil)
		entries, err := os.ReadDir(root)
		if err != nil {
			continue
		}
		removed := false
		for _, e := range entries {
			name := e.Name()
			date := name
			if strings.HasSuffix(name, ".tar.gz") {
				if e.IsDir() {
					continue
				}
				date = strings.TrimSuffix(name, ".tar.gz")
			} else if !e.IsDir() {
				continue
			}
			dt, err := time.ParseInLocation(time.DateOnly, date, time.Local)
			if err != nil || !dt.Before(cutoff) {
				continue
			}
			p := filepath.Join(root, name)
			var rmErr error
			if e.IsDir() {
				rmErr = os.RemoveAll(p)
			} else {
				rmErr = os.Remove(p)
			}
			if rmErr != nil {
				chatlog("archive_expire_error", "login", login, "date", date, "err", rmErr.Error())
				continue
			}
			removed = true
			archiveIndexDropDay(login, archiveDateInt(dt))
			chatlog("archive_expire", "login", login, "date", date, "retention_days", days)
		}
		if removed {
			invalidateArchiveCache(login)
		}
	}
}

// gcTokenUsage 清理超过 365 天的 token_usage 记录。
func gcTokenUsage() {
	defer act.Catch(nil)
	cutoff := time.Now().Unix() - 365*24*3600
	dbop.Exec(cf.DB(), `DELETE FROM token_usage WHERE unix_secs<?`, cutoff)
}

// gcDeviceRows 清理 used 超过滑动窗口的 device 行：
// 这些行对应的客户端已长期不活跃，是垃圾数据。
func gcDeviceRows() {
	defer act.Catch(nil)
	dbop.Exec(cf.DB(), `DELETE FROM device WHERE used<?`, time.Now().Unix()-deviceIdleWindow)
}

// taskTTL 终态 task 在 tasks.db 中的物理保留时限。
// 显示层（24h 隐藏）由 task/api.go SQL 过滤（status NOT IN done/abandoned OR updated > -24h）；
// 本常量给硬删兜底，避免终态条目无限累积；二者配合实现"24h 隐藏 + 7d 删除"分层。
const taskTTL = 7 * 24 * time.Hour

// gcExpiredTasks 清理 tasks.db 中状态为 done/abandoned 且 updated 早于 taskTTL 的记录。
// 搁置/等待不在内（搁置可能恢复）；task_steps 由 schema FK CASCADE 自动清理。
// 定时任务痕迹先按同一 cutoff 回收，再删 task 本体：两级用同一 TTL 才不会出现
// 「定义早于 task 消失」或反之的中间态。
func gcExpiredTasks() (cnt int) {
	defer act.Catch(nil)
	if tasksStore == nil {
		return
	}
	// 只算一次 cutoff，两个清理器用同一时间基准，避免跨秒边界出现「定义/task 清理口径错位」。
	cutoffSec := time.Now().Unix() - int64(taskTTL.Seconds())
	gcSchedArtifacts(cutoffSec)
	gcOnceSchedDefs()
	return tasksStore.PurgeExpiredAt(cutoffSec)
}

// schedArtifactTaskFilter 筛选「即将被 PurgeExpired 硬删的定时任务」：sched_id 非空
// （来源是定时任务定义）、未订住、终态、updated 早于 cutoff —— 与 PurgeExpired 的口径逐条对齐。
// 末尾的 ? 是 Go 计算的 cutoff（unix 秒）。
const schedArtifactTaskFilter = `sched_id<>'' AND pinned=0
	AND status IN ('done','abandoned') AND updated < ?`

// gcSchedArtifacts 按 task TTL 精确回收已完成执行记录：即将被 PurgeExpired 硬删的
// 定时任务，各自只删「自己那一条」执行记录，且要求该记录自身 status='done'
// （按 task_id 精确删，绝不按 schedule_id 整片删）。pending（尚无 task_id）与
// running 天然不被碰到。定义（闹钟）一律不动：周期定义只能手工删除，once 定义
// 由 gcOnceSchedDefs 按 once_at 宽限期独立回收 —— 两个清理器互不反推。
func gcSchedArtifacts(cutoffSec int64) (execCnt int) {
	if tasksStore == nil { // tasks.db 未初始化：无从判断哪些 task 已过期
		return 0
	}
	for _, r := range dbop.FetchRows(dbop.Query(tasksStore.DB(),
		`SELECT task_id FROM tasks WHERE `+schedArtifactTaskFilter, cutoffSec)) {
		if id := r.Str("task_id"); id != "" {
			execCnt += int(dbop.RowsAffected(dbop.Exec(cf.DB(),
				`DELETE FROM schedule_exec WHERE task_id=? AND status='done'`, id)))
		}
	}
	return execCnt
}

// schedOnceGracePeriod once 定义自动删除的宽限期：计划时刻（once_at）过去这么久，
// 定义连同其名下全部执行记录一并回收。基准取 once_at（定义里写的计划时刻），
// 不取跑完时间；不看 enabled、不看是否跑过、不加「仍在运行则跳过」守卫
// （单次运行时长上限远小于宽限期，不存在超期仍在跑的执行）。
const schedOnceGracePeriod = 24 * time.Hour

// gcOnceSchedDefs 回收过宽限期的 once 定义，连带整片删其名下执行记录 —— 这是
// 「删定义」动作本身，是唯一允许按 schedule_id 整片删执行记录的地方。周期定义
// （hourly/daily/weekly/monthly）只能手工删除，此处一律不碰。
func gcOnceSchedDefs() (execCnt, defCnt int) {
	cutoff := time.Now().Unix() - int64(schedOnceGracePeriod.Seconds())
	ids := make([]string, 0, 8)
	for _, r := range dbop.FetchRows(dbop.Query(cf.DB(),
		`SELECT id FROM scheduled_tasks WHERE repeat_type=? AND once_at IS NOT NULL
		 AND once_at < ?`, schedRepeatOnce, cutoff)) {
		if id := r.Str("id"); id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return 0, 0
	}
	ph := strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	execCnt = int(dbop.RowsAffected(dbop.Exec(cf.DB(),
		`DELETE FROM schedule_exec WHERE schedule_id IN (`+ph+`)`, args...)))
	defCnt = int(dbop.RowsAffected(dbop.Exec(cf.DB(),
		`DELETE FROM scheduled_tasks WHERE repeat_type=? AND id IN (`+ph+`)`,
		append([]any{schedRepeatOnce}, args...)...)))
	chatlog("gc_once_sched_defs", "scheds", len(ids), "execs", execCnt, "defs", defCnt)
	return execCnt, defCnt
}
