package serve

import (
	"database/sql"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// initArchiveIndexForTest 在测试中（loadConfig 之后）装载归档索引库，
// 并注册 t.Cleanup 关闭连接、置空全局状态，避免 archiveIndex 跨测试污染。
func initArchiveIndexForTest(t *testing.T) {
	t.Helper()
	closeArchiveIndex()
	initArchiveIndex()
	if archiveIndex == nil {
		t.Fatal("归档索引库初始化失败")
	}
	t.Cleanup(closeArchiveIndex)
}

// TestArchiveIndexInitAndClose 验证索引库可在测试中初始化、置空并重新初始化。
func TestArchiveIndexInitAndClose(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)
	if _, err := os.Stat(archiveIndexPath()); err != nil {
		t.Fatalf("索引库文件未创建: %v", err)
	}
	closeArchiveIndex()
	if archiveIndex != nil {
		t.Fatal("closeArchiveIndex 应置空 archiveIndex")
	}
	if rebuilt := initArchiveIndex(); rebuilt {
		t.Fatal("结构一致时不应触发重建")
	}
	if archiveIndex == nil {
		t.Fatal("重新初始化失败")
	}
}

// TestGCOneSessionWritesArchiveIndex 验证 gcOneSession 移入归档后增量写入索引：
// 会话行有标题，日期行累加会话目录字节数且 packed=0。
func TestGCOneSessionWritesArchiveIndex(t *testing.T) {
	skipCrossFs(t)
	_, uid := setupGCTest(t)
	initArchiveIndexForTest(t)
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-0000000000a1"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	insertSession(t, sid, uid, created, time.Now())

	hist := "{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"归档标题\"}]}\n"
	srcDir := SessionDir(login, sid)
	writeTestFile(t, filepath.Join(srcDir, "history.jsonl"), hist)
	extra := "hello-uploads"
	writeTestFile(t, filepath.Join(srcDir, "uploads", "a.txt"), extra)

	if !gcOneSession(sid, login, created, "") {
		t.Fatal("gcOneSession 应返回 done=true")
	}

	date := archiveDateInt(created)
	r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE id=? AND user=? AND date=?`, sid, login, date)
	if r == nil {
		t.Fatal("会话索引行未写入")
	}
	if got := r.Str("title"); got != "归档标题" {
		t.Errorf("title=%q, want %q", got, "归档标题")
	}
	d := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, date)
	if d == nil {
		t.Fatal("日期索引行未写入")
	}
	if got, want := d.Int("size"), int64(len(hist)+len(extra)); got != want {
		t.Errorf("size=%d, want %d", got, want)
	}
	if got := d.Int("packed"); got != 0 {
		t.Errorf("packed=%d, want 0", got)
	}
}

// TestArchiveIndexAddDayBytes 验证日期字节累加语义：未打包累加，已打包跳过不动。
func TestArchiveIndexAddDayBytes(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const user = "alice"
	d := 20240601
	// 首次累加建行
	archiveIndexAddDayBytes(user, d, 100)
	archiveIndexAddDayBytes(user, d, 50)
	r := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, user, d)
	if r == nil || r.Int("size") != 150 || r.Int("packed") != 0 {
		t.Fatalf("累加结果不符: %v", r)
	}
	// 已打包后累加被跳过
	archiveIndexPutDay(user, d, 999, true)
	archiveIndexAddDayBytes(user, d, 50)
	r = dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, user, d)
	if r == nil || r.Int("size") != 999 || r.Int("packed") != 1 {
		t.Fatalf("已打包日期不应被改动: %v", r)
	}
}

// TestArchiveIndexRecordMovedSession 直接验证归档后增量记索引的标题与字节统计逻辑。
func TestArchiveIndexRecordMovedSession(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const sid = "0190d5d0-1234-7000-8000-0000000000b1"
	dir := filepath.Join(workDir, "manual", sid)
	hist := "{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"移动标题\"}]}\n"
	writeTestFile(t, filepath.Join(dir, "history.jsonl"), hist)
	extra := "0123456789"
	writeTestFile(t, filepath.Join(dir, "sub", "b.txt"), extra)

	const date = 20240601
	archiveIndexRecordMovedSession("bob", date, dir, sid)

	r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE id=? AND user=? AND date=?`, sid, "bob", date)
	if r == nil || r.Str("title") != "移动标题" {
		t.Fatalf("会话索引行不符: %v", r)
	}
	d := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, "bob", date)
	if d == nil || d.Int("size") != int64(len(hist)+len(extra)) || d.Int("packed") != 0 {
		t.Fatalf("日期索引行不符: %v", d)
	}
}

// TestPackDateDirWritesArchiveIndex 验证打包成功后 dates 行置 packed=1 且 size 为 tar.gz 大小，
// 已存在的会话索引行不被改动。
func TestPackDateDirWritesArchiveIndex(t *testing.T) {
	setupGCTest(t)
	initArchiveIndexForTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)
	const date = "2024-07-01"
	const sid = "0190d5d0-1234-7000-8000-0000000000c1"

	dt, err := time.ParseInLocation(time.DateOnly, date, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	dateInt := archiveDateInt(dt)

	dir := filepath.Join(dataDir(login, nil), date)
	writeTestFile(t, filepath.Join(dir, "history.jsonl"), "{}")
	// 预置会话行（内容冻结，打包不得改动）
	archiveIndexPutSession(login, dateInt, archiveSession{ID: sid, Title: "旧标题"})

	packDateDir(login, date)

	dst := filepath.Join(dataDir(login, nil), date+".tar.gz")
	info, err := os.Stat(dst)
	if err != nil {
		t.Fatalf("tar.gz 未生成: %v", err)
	}
	d := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, dateInt)
	if d == nil {
		t.Fatal("日期索引行未写入")
	}
	if got := d.Int("size"); got != info.Size() {
		t.Errorf("size=%d, want %d", got, info.Size())
	}
	if got := d.Int("packed"); got != 1 {
		t.Errorf("packed=%d, want 1", got)
	}
	r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE id=? AND user=? AND date=?`, sid, login, dateInt)
	if r == nil || r.Str("title") != "旧标题" {
		t.Errorf("会话索引行不应被改动: %v", r)
	}
}

// TestGCExpiredArchivesDropsArchiveIndex 验证 gcExpiredArchives 删除超期归档时，
// 清理 dates 与 sessions 两表该日期的行，保留期内的行不受影响。
func TestGCExpiredArchivesDropsArchiveIndex(t *testing.T) {
	_, uid := setupGCTest(t)
	initArchiveIndexForTest(t)
	login := LoginOf(uid)
	root := dataDir(login, nil)

	now := time.Now().Local()
	oldDate := now.AddDate(0, 0, -150).Format(time.DateOnly)
	oldInt := archiveDateInt(now.AddDate(0, 0, -150))
	keepDate := now.AddDate(0, 0, -100).Format(time.DateOnly)
	keepInt := archiveDateInt(now.AddDate(0, 0, -100))

	writeEntry := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry(filepath.Join(root, oldDate, "s1", "history.jsonl"))
	writeEntry(filepath.Join(root, keepDate, "s2", "history.jsonl"))

	archiveIndexPutDay(login, oldInt, 11, false)
	archiveIndexPutSession(login, oldInt, archiveSession{ID: "s1", Title: "旧"})
	archiveIndexPutDay(login, keepInt, 22, false)
	archiveIndexPutSession(login, keepInt, archiveSession{ID: "s2", Title: "留"})

	dbop.Exec(cf.DB(), `UPDATE config SET val='100' WHERE key=?`, archiveRetentionKey)
	gcExpiredArchives()

	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=? AND date=?`, login, oldInt); r.Int("n") != 0 {
		t.Errorf("超期日期 dates 行应被删除, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=?`, login, oldInt); r.Int("n") != 0 {
		t.Errorf("超期日期 sessions 行应被删除, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=? AND date=?`, login, keepInt); r.Int("n") != 1 {
		t.Errorf("保留期内 dates 行应仍存在, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=?`, login, keepInt); r.Int("n") != 1 {
		t.Errorf("保留期内 sessions 行应仍存在, n=%d", r.Int("n"))
	}
}

// TestArchiveIndexWriteFailureDoesNotBlockGC 验证索引写入失败既不 panic 也不阻断 GC 主流程：
// 连接不可用时 helper 记 archive_index_error 日志；archiveIndex 为 nil 时静默 no-op；
// packDateDir / gcExpiredArchives 在索引坏掉时仍照常完成文件操作，现有 gc_* 日志不变。
func TestArchiveIndexWriteFailureDoesNotBlockGC(t *testing.T) {
	_, uid := setupGCTest(t)
	login := LoginOf(uid)

	var indexErrLogs, gcLogs int
	origLog := chatlog
	chatlog = func(msg string, args ...any) {
		switch {
		case strings.HasPrefix(msg, "archive_index_error"):
			indexErrLogs++
		case msg == "archive_expire", msg == "pack":
			gcLogs++
		}
	}
	t.Cleanup(func() { chatlog = origLog })

	// 1) 连接已关闭的索引库：写 helper 只记日志，不 panic
	db, err := openArchiveIndex()
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	archiveIndex = db
	t.Cleanup(closeArchiveIndex)

	const date = 20240601
	archiveIndexPutSession(login, date, archiveSession{ID: "sid-x", Title: "t"})
	archiveIndexAddDayBytes(login, date, 10)
	archiveIndexPutDay(login, date, 10, true)
	archiveIndexDropDay(login, date)
	archiveIndexDropUser(login)
	archiveIndexRecordMovedSession(login, date, t.TempDir(), "sid-x")
	if indexErrLogs == 0 {
		t.Fatal("索引写入失败应记 archive_index_error 日志")
	}

	// 2) archiveIndex 为 nil：所有 helper 静默 no-op
	closeArchiveIndex()
	before := indexErrLogs
	archiveIndexPutSession(login, date, archiveSession{ID: "sid-x", Title: "t"})
	archiveIndexAddDayBytes(login, date, 10)
	archiveIndexPutDay(login, date, 10, true)
	archiveIndexDropDay(login, date)
	archiveIndexDropUser(login)
	archiveIndexRecordMovedSession(login, date, t.TempDir(), "sid-x")
	if indexErrLogs != before {
		t.Fatalf("archiveIndex 为 nil 时不应记错误日志, 多了 %d 条", indexErrLogs-before)
	}

	// 3) 索引坏掉时 packDateDir / gcExpiredArchives 仍照常完成文件操作
	archiveIndex = db
	root := dataDir(login, nil)

	const pdate = "2024-07-02"
	writeTestFile(t, filepath.Join(root, pdate, "history.jsonl"), "{}")
	packDateDir(login, pdate)
	if _, err := os.Stat(filepath.Join(root, pdate+".tar.gz")); err != nil {
		t.Fatalf("索引不可用时 packDateDir 仍应产出 tar.gz: %v", err)
	}

	oldDate := time.Now().Local().AddDate(0, 0, -150).Format(time.DateOnly)
	oldDir := filepath.Join(root, oldDate, "s9")
	writeTestFile(t, filepath.Join(oldDir, "history.jsonl"), "{}")
	dbop.Exec(cf.DB(), `UPDATE config SET val='100' WHERE key=?`, archiveRetentionKey)
	gcExpiredArchives()
	if _, err := os.Stat(oldDir); !os.IsNotExist(err) {
		t.Fatalf("索引不可用时 gcExpiredArchives 仍应删除过期归档: %v", err)
	}

	if gcLogs == 0 {
		t.Fatal("现有 gc_* 日志应保持不变")
	}
}

// TestGCOneSessionToleratesBrokenArchiveIndex 验证索引不可用时 gcOneSession 仍完成会话归档。
func TestGCOneSessionToleratesBrokenArchiveIndex(t *testing.T) {
	skipCrossFs(t)
	_, uid := setupGCTest(t)
	login := LoginOf(uid)

	db, err := openArchiveIndex()
	if err != nil {
		t.Fatal(err)
	}
	db.Close()
	archiveIndex = db
	t.Cleanup(closeArchiveIndex)

	const sid = "0190d5d0-1234-7000-8000-0000000000d1"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 2, 10, 0, 0, 0, loc)
	insertSession(t, sid, uid, created, time.Now())
	writeTestFile(t, filepath.Join(SessionDir(login, sid), "history.jsonl"), "{}")

	if !gcOneSession(sid, login, created, "") {
		t.Fatal("索引不可用时 gcOneSession 仍应完成归档")
	}
	if _, err := os.Stat(filepath.Join(dataDir(login, &created), sid)); err != nil {
		t.Fatalf("会话未移入归档目录: %v", err)
	}
}

// TestDeleteUserDropsArchiveIndex 验证删除用户后其归档索引行被清理，其他用户不受影响。
func TestDeleteUserDropsArchiveIndex(t *testing.T) {
	loadConfig(18962, t.TempDir())
	register()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('deladmin', 'x', 1, 'deladmin')`)
	adminUID := mustUserID(t, "deladmin")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('delvictim', 'x', 0, 'delvictim')`)
	victimUID := mustUserID(t, "delvictim")
	clearLoginCacheOnCleanup(t)
	dev := bindTestDevice(t, adminUID)
	initArchiveIndexForTest(t)

	archiveIndexPutDay("delvictim", 20240102, 100, true)
	archiveIndexPutSessions("delvictim", 20240102, []archiveSession{{ID: "sid-del", Title: "标题"}})
	archiveIndexPutDay("keepuser", 20240102, 7, false)
	archiveIndexPutSessions("keepuser", 20240102, []archiveSession{{ID: "sid-keep", Title: "保留"}})

	code, _, body := apiCall(t, "DELETE", "/api/user/"+itoa(victimUID), "", dev)
	if code != http.StatusOK {
		t.Fatalf("删除用户应 200，got code=%d body=%s", code, body)
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT id FROM users WHERE id=?`, victimUID); row != nil {
		t.Fatal("用户行未被删除")
	}
	count := func(table, user string) int {
		row := dbop.QueryRow(archiveIndex, `SELECT COUNT(*) AS n FROM `+table+` WHERE user=?`, user)
		if row == nil {
			t.Fatalf("查询 %s 失败", table)
		}
		return int(row.Uint("n"))
	}
	if n := count("dates", "delvictim"); n != 0 {
		t.Fatalf("dates 残留 %d 行", n)
	}
	if n := count("sessions", "delvictim"); n != 0 {
		t.Fatalf("sessions 残留 %d 行", n)
	}
	if count("dates", "keepuser") != 1 || count("sessions", "keepuser") != 1 {
		t.Fatal("其他用户的索引行被误删")
	}
}

// TestArchiveScanSessionReconcile 验证读路径取数口径：未打包目录以目录 sid 集合为准
// （DB 补标题、缺行补插、孤儿行删除）；packed 日索引匹配时直接取 DB 会话行；
// 索引不可用时退化为纯文件扫描。
func TestArchiveScanSessionReconcile(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const login = "alice"
	root := archiveRoot(login)
	const (
		dirDate = "2024-05-01"
		tarDate = "2024-05-02"
	)
	writeTestFile(t, filepath.Join(root, dirDate, "s1", "history.jsonl"),
		"{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"文件标题1\"}]}\n")
	writeTestFile(t, filepath.Join(root, dirDate, "s2", "history.jsonl"),
		"{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"文件标题2\"}]}\n")
	tarPath := writeTestArchive(t, root, tarDate, map[string]string{
		"sX/history.jsonl": "{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"tar标题\"}]}\n",
	})

	dirDT, _ := time.ParseInLocation(time.DateOnly, dirDate, time.Local)
	dirInt := archiveDateInt(dirDT)
	tarDT, _ := time.ParseInLocation(time.DateOnly, tarDate, time.Local)
	tarInt := archiveDateInt(tarDT)
	tarInfo, err := os.Stat(tarPath)
	if err != nil {
		t.Fatal(err)
	}

	// 预置：s1 有 DB 行（自定义标题），s3 是目录里已不存在的孤儿行；打包日日期行匹配
	archiveIndexPutSession(login, dirInt, archiveSession{ID: "s1", Title: "DB标题1"})
	archiveIndexPutSession(login, dirInt, archiveSession{ID: "s3", Title: "孤儿"})
	archiveIndexPutDay(login, tarInt, tarInfo.Size(), true)
	archiveIndexPutSession(login, tarInt, archiveSession{ID: "sX", Title: "DB标题X"})

	titles := func(d archiveDay) map[string]string {
		m := map[string]string{}
		for _, s := range d.Sessions {
			m[s.ID] = s.Title
		}
		return m
	}
	indexByDate := func() map[string]archiveDay {
		m := map[string]archiveDay{}
		for _, d := range archiveScan(login) {
			m[d.Date] = d
		}
		return m
	}

	byDate := indexByDate()
	if got := titles(byDate[tarDate]); len(got) != 1 || got["sX"] != "DB标题X" {
		t.Errorf("packed 日会话=%v, want {sX: DB标题X}", got)
	}
	got := titles(byDate[dirDate])
	if len(got) != 2 || got["s1"] != "DB标题1" || got["s2"] != "文件标题2" {
		t.Errorf("未打包日会话=%v, want s1:DB标题1 s2:文件标题2", got)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, dirInt, "s2"); r == nil || r.Str("title") != "文件标题2" {
		t.Errorf("s2 标题未回填: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=? AND id=?`, login, dirInt, "s3"); r.Int("n") != 0 {
		t.Errorf("孤儿会话行未被删除")
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT packed FROM dates WHERE user=? AND date=?`, login, dirInt); r == nil || r.Int("packed") != 0 {
		t.Errorf("未打包日期行未补写: %v", r)
	}

	// 统计字节数走 SUM(dates.size)，索引不可用时退化为文件清点，两者结果一致
	wantBytes := tarInfo.Size() + archiveDirSize(filepath.Join(root, dirDate))
	if st := archiveStats(login, archiveScan(login)); st.Bytes != wantBytes {
		t.Errorf("索引统计 bytes=%d, want %d", st.Bytes, wantBytes)
	}

	// 索引不可用时退化为纯文件扫描
	closeArchiveIndex()
	byDate = indexByDate()
	if st := archiveStats(login, archiveScan(login)); st.Bytes != wantBytes {
		t.Errorf("无索引统计 bytes=%d, want %d", st.Bytes, wantBytes)
	}
	if got := titles(byDate[dirDate]); len(got) != 2 || got["s1"] != "文件标题1" || got["s2"] != "文件标题2" {
		t.Errorf("无索引未打包日会话=%v", got)
	}
	if got := titles(byDate[tarDate]); len(got) != 1 || got["sX"] != "tar标题" {
		t.Errorf("无索引 packed 日会话=%v, want sX:tar标题", got)
	}
}

// TestReconcileArchiveIndex 验证后台全量对账：以文件系统为准补齐缺失日期/会话行、
// 清理孤儿用户行与孤儿会话行，且跳过非法登录名的目录。
func TestReconcileArchiveIndex(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const login = "alice"
	root := archiveRoot(login)
	const (
		dirDate = "2024-05-01"
		tarDate = "2024-05-02"
	)
	writeTestFile(t, filepath.Join(root, dirDate, "s1", "history.jsonl"),
		"{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"文件标题1\"}]}\n")
	tarPath := writeTestArchive(t, root, tarDate, map[string]string{
		"sX/history.jsonl": "{\"role\":\"meta\",\"origin\":\"meta-attrs\",\"content\":[{\"type\":\"title\",\"text\":\"tar标题\"}]}\n",
	})
	tarInfo, err := os.Stat(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	dirDT, _ := time.ParseInLocation(time.DateOnly, dirDate, time.Local)
	dirInt := archiveDateInt(dirDT)
	tarDT, _ := time.ParseInLocation(time.DateOnly, tarDate, time.Local)
	tarInt := archiveDateInt(tarDT)

	// 非 login 目录（如残留的非法目录名）不应被对账
	writeTestFile(t, filepath.Join(workDir, "archive", "bad-name", dirDate, "s1", "history.jsonl"), "{}\n")
	// 预置孤儿：用户已无归档目录；alice 有一条日期无对应 dates 行的会话行
	archiveIndexPutDay("ghost", 20240101, 1, false)
	archiveIndexPutSession("ghost", 20240101, archiveSession{ID: "s0", Title: "幽灵"})
	archiveIndexPutSession(login, 20240909, archiveSession{ID: "s9", Title: "孤儿会话"})

	reconcileArchiveIndex()

	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=?`, "ghost"); r.Int("n") != 0 {
		t.Errorf("孤儿用户 dates 行未清理, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=?`, "ghost"); r.Int("n") != 0 {
		t.Errorf("孤儿用户 sessions 行未清理, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=?`, login, 20240909); r.Int("n") != 0 {
		t.Errorf("日期无 dates 行的孤儿会话未清理, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=? AND date=?`, "bad-name", dirInt); r.Int("n") != 0 {
		t.Errorf("非法登录名目录不应入索引, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, dirInt); r == nil || r.Int("packed") != 0 || r.Int("size") != archiveDirSize(filepath.Join(root, dirDate)) {
		t.Errorf("未打包日日期行不符: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, dirInt, "s1"); r == nil || r.Str("title") != "文件标题1" {
		t.Errorf("未打包日会话标题未回填: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, tarInt); r == nil || r.Int("packed") != 1 || r.Int("size") != tarInfo.Size() {
		t.Errorf("已打包日日期行不符: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, tarInt, "sX"); r == nil || r.Str("title") != "tar标题" {
		t.Errorf("已打包日会话标题未回填: %v", r)
	}
}

// TestReconcileArchiveIndexFourMismatches 一次构造四种不一致并验证全量对账全部修复：
// ① DB 缺行：磁盘有目录而 DB 无行；② DB 多行：DB 有日期/会话行而磁盘已无对应日或 sid；
// ③ tar size 变：已打包日的 size 陈旧且会话标题陈旧；④ 未打包日新增会话：磁盘多出 sid。
func TestReconcileArchiveIndexFourMismatches(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const login = "alice"
	root := archiveRoot(login)
	const (
		missingDate = "2024-05-01" // ① DB 缺行
		extraDate   = "2024-04-01" // ② DB 多行（磁盘无此日）
		tarDate     = "2024-05-02" // ③ tar size 变
		growDate    = "2024-05-03" // ④ 未打包日新增会话
	)
	metaTitle := func(s string) string {
		return `{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"` + s + `"}]}` + "\n"
	}
	writeTestFile(t, filepath.Join(root, missingDate, "m1", "history.jsonl"), metaTitle("缺行标题"))
	tarPath := writeTestArchive(t, root, tarDate, map[string]string{
		"sT/history.jsonl": metaTitle("tar新标题"),
	})
	tarInfo, err := os.Stat(tarPath)
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(root, growDate, "g1", "history.jsonl"), metaTitle("g1新标题"))
	writeTestFile(t, filepath.Join(root, growDate, "g2", "history.jsonl"), metaTitle("g2新标题"))

	dateInt := func(d string) int {
		dt, err := time.ParseInLocation(time.DateOnly, d, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		return archiveDateInt(dt)
	}

	// ② DB 多行：磁盘已无此日/此 sid
	archiveIndexPutDay(login, dateInt(extraDate), 12345, false)
	archiveIndexPutSession(login, dateInt(extraDate), archiveSession{ID: "x1", Title: "多余会话"})
	archiveIndexPutSession(login, 20240909, archiveSession{ID: "s9", Title: "孤儿会话"})
	// ③ 陈旧的 size 与会话标题
	archiveIndexPutDay(login, dateInt(tarDate), tarInfo.Size()+100, true)
	archiveIndexPutSession(login, dateInt(tarDate), archiveSession{ID: "sT", Title: "陈旧tar标题"})
	// ④ 只预置 g1，另有一条目录里已不存在的 sid
	archiveIndexPutDay(login, dateInt(growDate), archiveDirSize(filepath.Join(root, growDate)), false)
	archiveIndexPutSession(login, dateInt(growDate), archiveSession{ID: "g1", Title: "陈旧g1"})
	archiveIndexPutSession(login, dateInt(growDate), archiveSession{ID: "gX", Title: "孤儿gX"})

	reconcileArchiveIndex()

	// ① DB 缺行：日期行与会话行被补齐，标题来自磁盘
	if r := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, dateInt(missingDate)); r == nil || r.Int("packed") != 0 || r.Int("size") != archiveDirSize(filepath.Join(root, missingDate)) {
		t.Errorf("缺行日日期行未补齐: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, dateInt(missingDate), "m1"); r == nil || r.Str("title") != "缺行标题" {
		t.Errorf("缺行日会话行未补齐: %v", r)
	}
	// ② DB 多行：多余日期行、多余会话行与孤儿会话行都被删除
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=? AND date=?`, login, dateInt(extraDate)); r.Int("n") != 0 {
		t.Errorf("多余日期行未删除, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=?`, login, dateInt(extraDate)); r.Int("n") != 0 {
		t.Errorf("多余会话行未删除, n=%d", r.Int("n"))
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=?`, login, 20240909); r.Int("n") != 0 {
		t.Errorf("孤儿会话行未删除, n=%d", r.Int("n"))
	}
	// ③ tar size 变：size 回到真实文件大小，会话标题改为 tar 内标题
	if r := dbop.QueryRow(archiveIndex, `SELECT size, packed FROM dates WHERE user=? AND date=?`, login, dateInt(tarDate)); r == nil || r.Int("packed") != 1 || r.Int("size") != tarInfo.Size() {
		t.Errorf("打包日 size 未修正为 %d: %v", tarInfo.Size(), r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, dateInt(tarDate), "sT"); r == nil || r.Str("title") != "tar新标题" {
		t.Errorf("打包日会话标题未重扫修正: %v", r)
	}
	// ④ 未打包日新增会话：新增 sid 落库、已有 sid 标题被重扫纠正、消失 sid 行被删
	growInt := dateInt(growDate)
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, growInt, "g2"); r == nil || r.Str("title") != "g2新标题" {
		t.Errorf("新增会话行未写入: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, growInt, "g1"); r == nil || r.Str("title") != "g1新标题" {
		t.Errorf("已有会话标题未被重扫纠正: %v", r)
	}
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=? AND date=? AND id=?`, login, growInt, "gX"); r.Int("n") != 0 {
		t.Errorf("目录已无的会话行未删除")
	}
}

// TestReconcileArchiveIndexSingleFlight 验证 single-flight：已在跑时调用直接返回不做对账，
// 跑完后标志复位，下次调用可正常对账。
func TestReconcileArchiveIndexSingleFlight(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)
	// 对账会遍历当前 workDir，无历史并发测试操作该标志；失败也保证复位避免污染后续用例。
	archiveReconcileRunning.Store(false)
	t.Cleanup(func() { archiveReconcileRunning.Store(false) })

	archiveIndexPutDay("ghost", 20240101, 1, false)

	archiveReconcileRunning.Store(true)
	reconcileArchiveIndex()
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=?`, "ghost"); r.Int("n") != 1 {
		t.Fatalf("single-flight 已在跑时不应执行对账, ghost 行已被清理")
	}

	archiveReconcileRunning.Store(false)
	reconcileArchiveIndex()
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=?`, "ghost"); r.Int("n") != 0 {
		t.Errorf("对账后孤儿用户行未清理, n=%d", r.Int("n"))
	}
	if archiveReconcileRunning.Load() {
		t.Error("对账结束后标志应复位为 false")
	}
	// 标志复位后下一次调用应能再次执行对账
	archiveIndexPutDay("ghost2", 20240101, 1, false)
	reconcileArchiveIndex()
	if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user=?`, "ghost2"); r.Int("n") != 0 {
		t.Errorf("复位后再次对账未清理孤儿用户行, n=%d", r.Int("n"))
	}
}

// TestReconcileArchiveUserFullRescan 验证对账对未打包日做全量重扫并整体替换：
// 即便 DB 已有该 sid，也用磁盘 history.jsonl 的标题覆盖（修复陈旧/错误标题）。
func TestReconcileArchiveUserFullRescan(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const login = "alice"
	root := archiveRoot(login)
	const dirDate = "2024-05-01"
	writeTestFile(t, filepath.Join(root, dirDate, "s1", "history.jsonl"),
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"新标题"}]}`+"\n")
	dt, _ := time.ParseInLocation(time.DateOnly, dirDate, time.Local)
	dateInt := archiveDateInt(dt)

	// 预置陈旧标题（应被全量重扫纠正）
	archiveIndexPutDay(login, dateInt, archiveDirSize(filepath.Join(root, dirDate)), false)
	archiveIndexPutSession(login, dateInt, archiveSession{ID: "s1", Title: "陈旧标题"})

	reconcileArchiveUser(login)

	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, login, dateInt, "s1"); r == nil || r.Str("title") != "新标题" {
		t.Errorf("未打包日陈旧标题未被全量重扫纠正: %v", r)
	}
}

// TestReconcileArchiveIndexFaultIsolation 验证单个用户数据损坏不中断其余用户的对账：
// 损坏的 tar.gz（非合法 gzip）处理时不 panic，也不影响其他用户的索引重建。
func TestReconcileArchiveIndexFaultIsolation(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	const alice = "alice"
	aliceRoot := archiveRoot(alice)
	const aliceDate = "2024-05-01"
	writeTestFile(t, filepath.Join(aliceRoot, aliceDate, "s1", "history.jsonl"),
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"好用户标题"}]}`+"\n")

	// bob 的归档是一个内容损坏的 tar.gz（不是合法 gzip）。
	const bob = "bob"
	bobRoot := archiveRoot(bob)
	const bobDate = "2024-05-02"
	writeTestFile(t, filepath.Join(bobRoot, bobDate+".tar.gz"), "this is not a valid gzip payload")

	reconcileArchiveIndex()

	aliceDT, _ := time.ParseInLocation(time.DateOnly, aliceDate, time.Local)
	aliceInt := archiveDateInt(aliceDT)
	if r := dbop.QueryRow(archiveIndex, `SELECT title FROM sessions WHERE user=? AND date=? AND id=?`, alice, aliceInt, "s1"); r == nil || r.Str("title") != "好用户标题" {
		t.Errorf("好用户会话标题未回填: %v", r)
	}
	bobDT, _ := time.ParseInLocation(time.DateOnly, bobDate, time.Local)
	bobInt := archiveDateInt(bobDT)
	if r := dbop.QueryRow(archiveIndex, `SELECT packed FROM dates WHERE user=? AND date=?`, bob, bobInt); r == nil || r.Int("packed") != 1 {
		t.Errorf("损坏 tar 的日期行应仍写入 packed=1: %v", r)
	}
}

// TestArchiveIndexInitSchemaAndRebuildOnDrift 验证 initArchiveIndex 建出的表结构与
// 结构漂移时的删库重建：两表与 idx_sessions_user_date 存在；手工加多余表或改列后
// 重跑 initArchiveIndex → 库文件被删并重建，表结构回到预期。
func TestArchiveIndexInitSchemaAndRebuildOnDrift(t *testing.T) {
	loadConfig(18961, t.TempDir())
	initArchiveIndexForTest(t)

	names := func(q string) map[string]bool {
		t.Helper()
		rows, err := archiveIndex.Query(q)
		if err != nil {
			t.Fatalf("查询失败: %v", err)
		}
		defer rows.Close()
		m := map[string]bool{}
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				t.Fatalf("扫描失败: %v", err)
			}
			m[s] = true
		}
		return m
	}
	verify := func(when string) {
		t.Helper()
		tables := names(`SELECT name FROM sqlite_master WHERE type='table'`)
		for _, tbl := range []string{"dates", "sessions"} {
			if !tables[tbl] {
				t.Errorf("%s: 缺表 %s", when, tbl)
			}
		}
		if tables["junk"] {
			t.Errorf("%s: 多余表 junk 残留", when)
		}
		idxs := names(`SELECT name FROM sqlite_master WHERE type='index'`)
		if !idxs["idx_sessions_user_date"] {
			t.Errorf("%s: 缺索引 idx_sessions_user_date", when)
		}
		wantCols := map[string][]string{
			"dates":    {"user", "date", "size", "packed"},
			"sessions": {"id", "user", "date", "title"},
		}
		for tbl, want := range wantCols {
			got := names(`SELECT name FROM pragma_table_info('` + tbl + `')`)
			if len(got) != len(want) {
				t.Errorf("%s: 表 %s 列数=%d, want %d (%v)", when, tbl, len(got), len(want), got)
			}
			for _, c := range want {
				if !got[c] {
					t.Errorf("%s: 表 %s 缺列 %s", when, tbl, c)
				}
			}
		}
	}
	verify("首次建表")

	drift := func(when, mutate string) {
		t.Helper()
		closeArchiveIndex()
		raw, err := sql.Open("sqlite", archiveIndexPath())
		if err != nil {
			t.Fatalf("%s: 打开失败: %v", when, err)
		}
		// 不删库则哨兵行必然残留（initArchiveIndex 不会删数据行），以此证明库被重新创建。
		for _, stmt := range []string{mutate, `INSERT INTO dates(user,date,size,packed) VALUES('sentinel',1,1,0)`} {
			if _, err := raw.Exec(stmt); err != nil {
				raw.Close()
				t.Fatalf("%s: 制造漂移失败: %v", when, err)
			}
		}
		raw.Close()

		if !initArchiveIndex() {
			t.Fatalf("%s: 结构漂移应触发重建", when)
		}
		if archiveIndex == nil {
			t.Fatalf("%s: 重建后索引句柄为 nil", when)
		}
		if r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM dates WHERE user='sentinel'`); r == nil || r.Int("n") != 0 {
			t.Errorf("%s: 库文件未被删除重建（哨兵行仍在）", when)
		}
		verify(when)
	}

	drift("多余表", `CREATE TABLE junk(x INTEGER)`)
	drift("改列", `ALTER TABLE dates ADD COLUMN junk2 TEXT`)
}

// TestArchiveAPIBackfillsClearedSessions 验证手工清空 sessions 行后 GET /api/archive
// 仍返回标题（未打包日复用现场扫描，已打包日回退扫 tar），且响应结构与之前一致。
func TestArchiveAPIBackfillsClearedSessions(t *testing.T) {
	const login = "archbackfill"
	root, dev := setupArchiveAPITest(t, login)
	initArchiveIndexForTest(t)

	const (
		date1 = "2024-03-10"
		date2 = "2024-03-15"
		sidA  = "0190d5d0-0000-7000-8000-00000000001a"
		sidC  = "0190d5d0-0000-7000-8000-00000000001c"
	)
	histA := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"未打包消息"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"未打包标题"}]}`,
	}, "\n") + "\n"
	histC := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"打包消息"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"打包标题"}]}`,
	}, "\n") + "\n"
	writeTestFile(t, filepath.Join(root, date1, sidA, "history.jsonl"), histA)
	writeTestFile(t, filepath.Join(root, date1, sidA, "uploads", "a.txt"), "dir-content")
	writeTestArchive(t, root, date2, map[string]string{
		sidC + "/history.jsonl": histC,
		sidC + "/uploads/b.txt": "tar-content",
	})

	countSessions := func() int {
		r := dbop.QueryRow(archiveIndex, `SELECT count(*) AS n FROM sessions WHERE user=?`, login)
		if r == nil {
			t.Fatal("查询 sessions 行数失败")
		}
		return int(r.Int("n"))
	}

	invalidateArchiveCache(login)
	code, raw, body := apiCall(t, "GET", "/api/archive", "", dev)
	if code != http.StatusOK {
		t.Fatalf("归档列表应 200，got %d body=%s", code, body)
	}
	before := decodeEscapeObject(t, raw)
	bodyBefore := body
	if n := countSessions(); n != 2 {
		t.Fatalf("首次 GET 后应写入 2 条 sessions 行，got %d", n)
	}

	// 手工清空全部 sessions 行（dates 行保留）。
	if _, err := archiveIndex.Exec(`DELETE FROM sessions WHERE user=?`, login); err != nil {
		t.Fatalf("清空 sessions 行失败: %v", err)
	}
	if n := countSessions(); n != 0 {
		t.Fatalf("清空后 sessions 行数 = %d, want 0", n)
	}

	invalidateArchiveCache(login)
	code, raw, body = apiCall(t, "GET", "/api/archive", "", dev)
	if code != http.StatusOK {
		t.Fatalf("清空后归档列表应 200，got %d body=%s", code, body)
	}
	after := decodeEscapeObject(t, raw)
	if !reflect.DeepEqual(before, after) {
		t.Errorf("清空 sessions 行后响应应与之前一致\nbefore=%s\nafter=%s", bodyBefore, body)
	}
	if n := countSessions(); n != 2 {
		t.Errorf("回填后 sessions 行数 = %d, want 2", n)
	}
}
