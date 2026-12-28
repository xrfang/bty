package serve

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"errors"
	"syscall"

	"go.xrfang.cn/dbop/v2"
)

// setupGCTest 为 GC/Pack 测试准备最小环境：
//   - 临时 workdir（隔离 DB、日志、归档目录）
//   - loadConfig 初始化全局 cf / chatlog
//   - 一个 admin 用户 + 一个普通用户，返回 id 供测试使用
//
// 注意：会改全局 cf / workDir，因此本测试不能与依赖不同 cf 的测试并行运行。
func setupGCTest(t *testing.T) (adminUID, userUID uint64) {
	t.Helper()
	tmp, err := os.MkdirTemp("", "bty-gc-")
	if err != nil {
		t.Fatal(err)
	}
	// t.Cleanup 而非 defer：defer 在 setupGCTest 返回时就执行，导致测试体跑时 tmp
	// 已被删（cf.DB() 文件、日志目录、SessionDir 父目录都不在了），后续断言全失效。
	t.Cleanup(func() { os.RemoveAll(tmp) })
	loadConfig(9999, tmp)

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name)
		VALUES (?, ?, ?, ?)`, "admin", "", 1, "Admin")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name)
		VALUES (?, ?, ?, ?)`, "alice", "", 0, "Alice")
	adminUID = dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "admin").Uint("id")
	userUID = dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")

	LoadLoginCache()
	return
}

// insertSession 插入一条指定 created/updated 时间的 session 行。
// created/updated 存 unix 秒。
func insertSession(t *testing.T, sid string, uid uint64, created, updated time.Time) {
	t.Helper()
	insertSessionWithOrigin(t, sid, uid, created, updated, "")
}

// insertSessionWithOrigin 同 insertSession，但可指定 origin。
func insertSessionWithOrigin(t *testing.T, sid string, uid uint64, created, updated time.Time, origin string) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title, created, updated, origin)
		VALUES (?, ?, ?, ?, ?, ?)`,
		sid, uid, "t",
		created.Unix(),
		updated.Unix(), origin)
}

// skipCrossFs 探测当前环境是否支持跨子目录 os.Rename。
// 在 botany sandbox 环境里，/root 是 bind mount 到 sda1 的子视图，
// 跨子目录的 rename(2) 返回 EXDEV (errno 18)，导致依赖 Rename
// 成功路径的 happy-path 测试无法跑。探测到此情形时调用 t.Skip。
// 生产环境 / 本地 Linux 不受影响。
func skipCrossFs(t *testing.T) {
	t.Helper()
	base, err := os.MkdirTemp("", "bty-cf-")
	if err != nil {
		// 探测本身失败就当非 sandbox，继续跑
		return
	}
	defer os.RemoveAll(base)
	a := filepath.Join(base, "a")
	b := filepath.Join(base, "b", "x")
	if err := os.MkdirAll(filepath.Dir(b), 0755); err != nil {
		return
	}
	if err := os.WriteFile(a, nil, 0644); err != nil {
		return
	}
	if err := os.Rename(a, b); err != nil && errors.Is(err, syscall.EXDEV) {
		t.Skipf("sandbox mount namespace causes EXDEV on cross-dir Rename: %v", err)
	}
	// 探测成功不需清理，defer 已经处理
}

// ---------- T1: dataDir ----------

func TestDataDir(t *testing.T) {
	tmp, err := os.MkdirTemp("", "bty-gc-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(tmp)
	oldWork := workDir
	defer func() { workDir = oldWork }()
	workDir = tmp

	login := "42"

	// 1) nil date → 仅 archive/<login>
	got := dataDir(login, nil)
	want := filepath.Join(tmp, "archive", "42")
	if got != want {
		t.Errorf("dataDir(nil) = %q, want %q", got, want)
	}

	// 2) 非 nil date → archive/<login>/<本地日期>
	loc, err := time.LoadLocation("Local")
	if err != nil {
		t.Fatal(err)
	}
	localNoon := time.Date(2024, 6, 15, 12, 0, 0, 0, loc)
	got = dataDir(login, &localNoon)
	want = filepath.Join(tmp, "archive", "42", "2024-06-15")
	if got != want {
		t.Errorf("dataDir(date) = %q, want %q", got, want)
	}
}

// ---------- T2: computeCutoffDate empty ----------

func TestComputeCutoffEmpty(t *testing.T) {
	_, userUID := setupGCTest(t)

	got := computeCutoffDate(LoginOf(userUID))
	if got != math.MaxInt64 {
		t.Errorf("computeCutoffEmpty = %d, want math.MaxInt64", got)
	}
}

// ---------- T3: computeCutoffDate with sessions ----------

func TestComputeCutoffWithSessions(t *testing.T) {
	_, userUID := setupGCTest(t)

	loc, _ := time.LoadLocation("Local")
	earliest := time.Date(2024, 1, 15, 23, 30, 0, 0, loc) // 2024-01-15 本地
	insertSession(t, "s1", userUID, earliest, time.Now())
	insertSession(t, "s2", userUID,
		time.Date(2024, 3, 10, 8, 0, 0, 0, loc), time.Now())
	insertSession(t, "s3", userUID,
		time.Date(2024, 2, 20, 14, 0, 0, 0, loc), time.Now())

	got := computeCutoffDate(LoginOf(userUID))
	// earliest = 2024-01-15，本地化后减一天 = 2024-01-14 零点
	want := time.Date(2024, 1, 14, 0, 0, 0, 0, loc).Unix()
	if got != want {
		t.Errorf("computeCutoff = %d, want %d", got, want)
	}
}

// ---------- T4: gcOneSession happy path ----------

func TestGCOneSessionHappy(t *testing.T) {
	skipCrossFs(t)
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-000000000001"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	insertSession(t, sid, uid, created, time.Now())

	// 准备磁盘 session 目录（gcOneSession 要求 src 必须存在才能 Rename 成功）
	srcDir := SessionDir(LoginOf(uid), sid)
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "history.jsonl"), []byte("hello"), 0644); err != nil {
		t.Fatal(err)
	}

	if !gcOneSession(sid, LoginOf(uid), created, "") {
		t.Fatal("gcOneSession returned done=false on happy path")
	}

	// DB 行应已删除
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sid); r != nil {
		t.Errorf("session row still present: %v", r["id"])
	}

	// 源目录应已不存在
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Errorf("source dir still exists: err=%v", err)
	}

	// 归档目录应有 session 子目录，且包含 history.jsonl
	wantDate := created.Local().Format(time.DateOnly)
	archived := filepath.Join(dataDir(login, nil), wantDate, sid, "history.jsonl")
	if _, err := os.Stat(archived); err != nil {
		t.Errorf("archived file missing: %v", err)
	}
}

// ---------- T5: gcOneSession skip active ----------

func TestGCOneSessionActive(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-000000000002"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	insertSession(t, sid, uid, created, time.Now())

	srcDir := SessionDir(login, sid)
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 把 sid 注册成 in-flight chat
	regID := Register(sid, func() {})
	defer Unregister(sid, regID)

	if gcOneSession(sid, login, created, "") {
		t.Fatal("gcOneSession returned done=true for active session")
	}

	// DB 行应保留
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sid); r == nil {
		t.Errorf("active session row was deleted")
	}

	// 源目录应保留
	if _, err := os.Stat(srcDir); err != nil {
		t.Errorf("source dir gone for active session: %v", err)
	}
}

// ---------- T6: gcOneSession rename 失败仍完成清理（rename 尽力而为） ----------

func TestGCOneSessionOnRenameFailure(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-000000000003"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	insertSession(t, sid, uid, created, time.Now())

	srcDir := SessionDir(LoginOf(uid), sid)
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}

	// 在目的路径预先放一个**文件**（非目录），使 os.Rename 失败。
	dstParent := dataDir(login, &created)
	if err := os.MkdirAll(dstParent, 0755); err != nil {
		t.Fatal(err)
	}
	dstPath := filepath.Join(dstParent, sid)
	if err := os.WriteFile(dstPath, []byte("blocker"), 0644); err != nil {
		t.Fatal(err)
	}

	// rename 失败被忽略，但清理照常完成：DB 行删除、返回 done=true。
	if !gcOneSession(sid, LoginOf(uid), created, "") {
		t.Error("gcOneSession should return done=true even when rename fails")
	}

	// DB 行应已删除。
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sid); r != nil {
		t.Error("session row should be deleted after gc")
	}

	// 源目录因 rename 失败而残留。
	if _, err := os.Stat(srcDir); err != nil {
		t.Errorf("source dir should remain after failed rename: %v", err)
	}
}

// ---------- T7: packDateDir round-trip (B1 regression) ----------

func TestPackDateDirRoundTrip(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)
	const date = "2024-05-10"

	// 准备源目录：多个文件 + 子目录
	src := dataDir(login, nil)
	if err := os.MkdirAll(filepath.Join(src, date), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string][]byte{
		"a.txt":             []byte("hello world"),
		"b.txt":             []byte(strings.Repeat("x", 1024)), // 1KB
		"sub/c.txt":         []byte("nested"),
		"sub/deeper/d.json": []byte(`{"k":"v"}`),
		"empty.bin":         {},
	}
	for rel, body := range files {
		full := filepath.Join(src, date, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, body, 0644); err != nil {
			t.Fatal(err)
		}
	}

	packDateDir(LoginOf(uid), date)

	dst := filepath.Join(src, date+".tar.gz")
	tmp := dst + ".tmp"

	// 1) .tar.gz 必须存在，.tmp 必须清理
	if _, err := os.Stat(dst); err != nil {
		t.Fatalf("pack output missing: %v", err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("tmp file not cleaned: err=%v", err)
	}

	// 2) 源目录必须被 RemoveAll
	if _, err := os.Stat(filepath.Join(src, date)); !os.IsNotExist(err) {
		t.Errorf("source dir not removed: err=%v", err)
	}

	// 3) gzip footer 校验：最后 8 字节是 CRC32(LE) + ISIZE(LE)，非空归档两者均非零
	gzBytes, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	if len(gzBytes) < 8 {
		t.Fatalf("gz file too small: %d bytes", len(gzBytes))
	}
	tail := gzBytes[len(gzBytes)-8:]
	allZero := true
	for _, b := range tail {
		if b != 0 {
			allZero = false
			break
		}
	}
	if allZero {
		t.Error("gzip footer is all zeros → gw.Close() probably didn't run (B1 regression)")
	}

	// 4) 解压并校验内容
	gz, err := os.Open(dst)
	if err != nil {
		t.Fatal(err)
	}
	defer gz.Close()
	gr, err := gzip.NewReader(gz)
	if err != nil {
		t.Fatalf("gzip header invalid (B1 regression?): %v", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	gotFiles := map[string][]byte{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if h.Typeflag != tar.TypeReg {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read %s: %v", h.Name, err)
		}
		gotFiles[h.Name] = body
	}

	// tar 内路径前缀为 <date>/<rel>，且用正斜杠
	want := map[string][]byte{}
	for rel, body := range files {
		want[filepath.ToSlash(filepath.Join(date, rel))] = body
	}
	if len(gotFiles) != len(want) {
		t.Errorf("file count: got %d, want %d (%v)", len(gotFiles), len(want), gotFiles)
	}
	for name, body := range want {
		g, ok := gotFiles[name]
		if !ok {
			t.Errorf("missing in archive: %s", name)
			continue
		}
		if string(g) != string(body) {
			t.Errorf("content mismatch for %s: got %q, want %q", name, g, body)
		}
	}
}

// ---------- T8: packDateDir 源目录不存在 ----------

func TestPackDateDirMissingSrc(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)
	const date = "2099-01-01" // 不存在的日期

	// 提前建好父目录，否则 WalkDir 在根就 ENOENT
	if err := os.MkdirAll(dataDir(login, nil), 0755); err != nil {
		t.Fatal(err)
	}

	// packDateDir 内部会 panic（WalkDir 第一次回调 e=ENOENT），
	// 但 defer act.Catch(&err) 把 err 带出来，函数不挂
	packDateDir(LoginOf(uid), date)

	dst := filepath.Join(dataDir(login, nil), date+".tar.gz")
	tmp := dst + ".tmp"
	if _, err := os.Stat(dst); !os.IsNotExist(err) {
		t.Errorf("dst should not exist for missing src: err=%v", err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("tmp should be cleaned after error: err=%v", err)
	}
}

// ---------- T9: packArchives 全流程 ----------

func TestPackArchivesFull(t *testing.T) {
	adminUID, userUID := setupGCTest(t)

	// 准备归档目录结构：
	//   archive/<userUID>/
	//     2024-01-01/    <-- 早于 cutoff，应该 pack
	//     2024-01-02/    <-- 早于 cutoff，应该 pack
	//     2024-12-31/    <-- 晚于 cutoff，应该保留
	//   archive/<adminUID>/
	//     2099-01-01/    <-- admin 无 session，cutoff=math.MaxInt64，会被 pack
	for _, uid := range []uint64{userUID, adminUID} {
		login := LoginOf(uid)
		root := dataDir(login, nil)
		if err := os.MkdirAll(root, 0755); err != nil {
			t.Fatal(err)
		}
	}
	writeDate := func(uid uint64, date string) {
		login := LoginOf(uid)
		d := filepath.Join(dataDir(login, nil), date)
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "history.jsonl"),
			[]byte("{\"role\":\"user\"}\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeDate(userUID, "2024-01-01")
	writeDate(userUID, "2024-01-02")
	writeDate(userUID, "2024-12-31")
	writeDate(adminUID, "2099-01-01")

	// 给 userUID 留一个 session 在 2024-06-01 → cutoff = 2024-05-31
	loc, _ := time.LoadLocation("Local")
	insertSession(t, "s-keep", userUID,
		time.Date(2024, 6, 1, 10, 0, 0, 0, loc), time.Now())

	packArchives()

	// userUID: 1-1, 1-2 应被打包；12-31 应保留
	checkPacked := func(uid uint64, date string, wantPacked bool) {
		login := LoginOf(uid)
		t.Helper()
		dir := filepath.Join(dataDir(login, nil), date)
		gz := filepath.Join(dataDir(login, nil), date+".tar.gz")
		_, dirErr := os.Stat(dir)
		_, gzErr := os.Stat(gz)
		if wantPacked {
			if !os.IsNotExist(dirErr) {
				t.Errorf("uid=%d date=%s: dir still present (want packed): err=%v", uid, date, dirErr)
			}
			if gzErr != nil {
				t.Errorf("uid=%d date=%s: tar.gz missing: %v", uid, date, gzErr)
			}
		} else {
			if dirErr != nil {
				t.Errorf("uid=%d date=%s: dir missing (want preserved): %v", uid, date, dirErr)
			}
			if !os.IsNotExist(gzErr) {
				t.Errorf("uid=%d date=%s: tar.gz unexpectedly exists", uid, date)
			}
		}
	}
	checkPacked(userUID, "2024-01-01", true)
	checkPacked(userUID, "2024-01-02", true)
	checkPacked(userUID, "2024-12-31", false)
	checkPacked(adminUID, "2099-01-01", true) // cutoff=math.MaxInt64 → 全打包
}

// ---------- T10: gcExpiredSessions ----------

func TestGCExpiredSessions(t *testing.T) {
	skipCrossFs(t)
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	old := "0190d5d0-1234-7000-8000-000000000010"
	fresh := "0190d5d0-1234-7000-8000-000000000011"
	sched := "0190d5d0-1234-7000-8000-000000000012"
	loc, _ := time.LoadLocation("Local")
	oldCreated := time.Date(2024, 1, 1, 10, 0, 0, 0, loc)
	freshCreated := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)

	// old: 40 天前更新 → 必中 GC
	insertSession(t, old, uid, oldCreated, time.Now().Add(-40*24*time.Hour))
	// fresh: 昨天更新 → 跳过
	insertSession(t, fresh, uid, freshCreated, time.Now().Add(-24*time.Hour))
	// sched: 40 天前更新的定时任务执行会话 → 也必中 GC，但只删不归档
	insertSessionWithOrigin(t, sched, uid, oldCreated, time.Now().Add(-40*24*time.Hour), sessionOriginScheduled)

	// 给三个 session 都准备磁盘目录
	for _, sid := range []string{old, fresh, sched} {
		d := SessionDir(LoginOf(uid), sid)
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(d, "history.jsonl"),
			[]byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	cnt := gcExpiredSessions()
	if cnt != 2 {
		t.Errorf("gcExpiredSessions cnt=%d, want 2", cnt)
	}

	// old 应已被挪走 + DB 行删除
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", old); r != nil {
		t.Errorf("old session row still in DB: %v", r["id"])
	}
	wantDate := oldCreated.Local().Format(time.DateOnly)
	if _, err := os.Stat(filepath.Join(dataDir(login, nil), wantDate, old)); err != nil {
		t.Errorf("old session archive missing: %v", err)
	}

	// sched 应被删除且不产生归档目录
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sched); r != nil {
		t.Errorf("scheduled session row still in DB: %v", r["id"])
	}
	if _, err := os.Stat(filepath.Join(dataDir(login, nil), wantDate, sched)); !os.IsNotExist(err) {
		t.Errorf("scheduled session should not be archived: err=%v", err)
	}

	// fresh 应保留
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", fresh); r == nil {
		t.Errorf("fresh session row deleted (should be skipped)")
	}
	if _, err := os.Stat(SessionDir(LoginOf(uid), fresh)); err != nil {
		t.Errorf("fresh session dir missing: %v", err)
	}
}

// ---------- T11: gcOneSession 定时任务执行会话：直接删、不归档 ----------

func TestGCOneSessionScheduled(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-000000000013"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	insertSessionWithOrigin(t, sid, uid, created, time.Now(), sessionOriginScheduled)

	srcDir := SessionDir(login, sid)
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "history.jsonl"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	if !gcOneSession(sid, login, created, sessionOriginScheduled) {
		t.Fatal("gcOneSession returned done=false for scheduled session")
	}

	// DB 行应已删除。
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sid); r != nil {
		t.Errorf("scheduled session row still in DB: %v", r["id"])
	}
	// 源目录应已被直接删除（不是 rename 到 archive）。
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Errorf("scheduled source dir still exists: err=%v", err)
	}
	// archive 下不应产生任何该 session 的目录。
	wantDate := created.Local().Format(time.DateOnly)
	archived := filepath.Join(dataDir(login, nil), wantDate, sid)
	if _, err := os.Stat(archived); !os.IsNotExist(err) {
		t.Errorf("scheduled session should not be archived: err=%v", err)
	}
}

func TestGCExpiredArchives(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)
	root := dataDir(login, nil)

	now := time.Now().Local()
	// 保留 100 天备份数据；归档目录按会话日期命名，会话 30 天后归档，
	// 因此按会话日期的阈值为 100+30=130 天。
	oldDirDate := now.AddDate(0, 0, -150).Format(time.DateOnly)
	oldTarDate := now.AddDate(0, 0, -131).Format(time.DateOnly)
	keepDate := now.AddDate(0, 0, -129).Format(time.DateOnly)

	writeEntry := func(p string) {
		if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	writeEntry(filepath.Join(root, oldDirDate, "s1", "history.jsonl"))
	writeEntry(filepath.Join(root, oldTarDate+".tar.gz"))
	writeEntry(filepath.Join(root, keepDate, "s2", "history.jsonl"))

	// 未设置（0）时永久保留：不删除任何归档。
	gcExpiredArchives()
	if _, err := os.Stat(filepath.Join(root, oldDirDate)); err != nil {
		t.Fatalf("默认永久保留不应删除旧归档: %v", err)
	}

	// 设置为保留 100 天：早于 N+30 天阈值的目录与 tar.gz 删除，阈值内的保留。
	dbop.Exec(cf.DB(), `UPDATE config SET val='100' WHERE key=?`, archiveRetentionKey)
	gcExpiredArchives()

	if _, err := os.Stat(filepath.Join(root, oldDirDate)); !os.IsNotExist(err) {
		t.Errorf("超期日期目录应被删除: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, oldTarDate+".tar.gz")); !os.IsNotExist(err) {
		t.Errorf("超期 tar.gz 应被删除: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(root, keepDate, "s2", "history.jsonl")); err != nil {
		t.Errorf("保留期内归档不应被删除: %v", err)
	}
}

// ---------- T12: gcExpiredSessions 全链路覆盖 scheduled 分流（不依赖 Rename） ----------

func TestGCExpiredSessionsScheduled(t *testing.T) {
	setupGCTest(t)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "alice").Uint("id")
	login := LoginOf(uid)

	const sid = "0190d5d0-1234-7000-8000-000000000014"
	loc, _ := time.LoadLocation("Local")
	created := time.Date(2024, 6, 1, 10, 0, 0, 0, loc)
	// 40 天前更新 + origin='scheduled'：SELECT 只按时间命中，分流后直接删。
	insertSessionWithOrigin(t, sid, uid, created, time.Now().Add(-40*24*time.Hour), sessionOriginScheduled)

	srcDir := SessionDir(login, sid)
	if err := os.MkdirAll(srcDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "history.jsonl"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}

	if cnt := gcExpiredSessions(); cnt != 1 {
		t.Errorf("gcExpiredSessions cnt=%d, want 1", cnt)
	}
	if r := dbop.QueryRow(cf.DB(), "SELECT id FROM sessions WHERE id=?", sid); r != nil {
		t.Errorf("scheduled session row still in DB: %v", r["id"])
	}
	if _, err := os.Stat(srcDir); !os.IsNotExist(err) {
		t.Errorf("scheduled source dir still exists: err=%v", err)
	}
	wantDate := created.Local().Format(time.DateOnly)
	if _, err := os.Stat(filepath.Join(dataDir(login, nil), wantDate, sid)); !os.IsNotExist(err) {
		t.Errorf("scheduled session should not be archived: err=%v", err)
	}
}
