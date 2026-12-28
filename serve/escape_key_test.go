package serve

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// setupEscapeEnv 准备隔离环境：临时 workdir（DB）+ 临时宿主 HOME + 沙箱目录。
// 返回 db、沙箱目录与测试用户 uid。
func setupEscapeEnv(t *testing.T) (*sql.DB, string, uint64) {
	t.Helper()
	host := t.TempDir()
	t.Setenv("HOME", host)
	tmp := t.TempDir()
	loadConfig(9999, tmp)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"alice", "", 0, "Alice")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login='alice'").Uint("id")
	LoadLoginCache()
	sandboxDir := userHomePath("alice")
	if err := os.MkdirAll(sandboxDir, 0700); err != nil {
		t.Fatal(err)
	}
	return cf.DB(), sandboxDir, uid
}

// addEscapeSession 插入会话行，updated 指定最后活动时间。
func addEscapeSession(t *testing.T, db *sql.DB, uid uint64, sid string, updated time.Time) {
	t.Helper()
	if _, err := db.Exec(`INSERT INTO sessions (id, user_id, title, created, updated)
		VALUES (?, ?, 't', ?, ?)`,
		sid, uid,
		updated.Unix(),
		updated.Unix()); err != nil {
		t.Fatal(err)
	}
}

// escapeAuditRow 是 escape_audit 中一行的关键字段。
type escapeAuditRow struct {
	UserID    uint64
	SessionID string
	Action    string
	Reason    string
	Comment   string
}

// escapeAuditRows 取某用户的审计行（按 id 升序）。
func escapeAuditRows(t *testing.T, db *sql.DB, uid uint64) []escapeAuditRow {
	t.Helper()
	rows, err := db.Query(`SELECT user_id, session_id, action, reason, key_comment
		FROM escape_audit WHERE user_id=? ORDER BY id`, uid)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []escapeAuditRow
	for rows.Next() {
		var r escapeAuditRow
		if err := rows.Scan(&r.UserID, &r.SessionID, &r.Action, &r.Reason, &r.Comment); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// countEscapeLines 统计文件中含 sub 的行数（文件不存在按 0 行）。
func countEscapeLines(t *testing.T, path, sub string) int {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0
		}
		t.Fatal(err)
	}
	n := 0
	for l := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(l, sub) {
			n++
		}
	}
	return n
}

// escapeBotanyKeyFiles 返回沙箱 .ssh 下所有 botany 私钥文件名。
func escapeBotanyKeyFiles(t *testing.T, sandboxDir string) []string {
	t.Helper()
	matches, err := filepath.Glob(filepath.Join(sandboxDir, ".ssh", escapeKeyPrefix+"*"))
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, 0, len(matches))
	for _, p := range matches {
		names = append(names, filepath.Base(p))
	}
	return names
}

// escapeWantIdentity 是沙箱 ssh config 中该用户 IdentityFile 行的规范文本（无首部空白）。
func escapeWantIdentity(uid uint64) string {
	return strings.TrimSpace(escapeIdentityLine(uid))
}

// escapeHostHeader 是回环块应有的 Host 行。
func escapeHostHeader() string {
	return "Host " + strings.Join(escapeLoopbackAliases, " ")
}

// escapeJoinLines 把若干行拼成文件正文（末行带换行）。
func escapeJoinLines(lines ...string) string {
	return strings.Join(lines, "\n") + "\n"
}

// mustEscapeUnlock 是 escapeUnlock 的带断言包装。
func mustEscapeUnlock(t *testing.T, db *sql.DB, sandboxDir string, uid uint64, sid string) {
	t.Helper()
	if err := escapeUnlock(db, sandboxDir, uid, sid); err != nil {
		t.Fatalf("unlock(uid=%d sid=%q): %v", uid, sid, err)
	}
}

// mustEscapeLock 是 escapeLock 的带断言包装。
func mustEscapeLock(t *testing.T, db *sql.DB, sandboxDir string, uid uint64, sid, reason string) {
	t.Helper()
	if err := escapeLock(db, sandboxDir, uid, sid, reason); err != nil {
		t.Fatalf("lock(uid=%d sid=%q reason=%q): %v", uid, sid, reason, err)
	}
}

// TestEscapeSingleKeyPerUser 每用户恒一把钥匙：两个会话先后开锁不会产生第二把。
// 私钥按 uid 命名，宿主 authorized_keys 与沙箱 config 各恒一行。
func TestEscapeSingleKeyPerUser(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	sidA := "0190d5d0-1234-7000-8000-esc00000000a1"
	sidB := "0190d5d0-1234-7000-8000-esc00000000b1"
	addEscapeSession(t, db, uid, sidA, time.Now())
	addEscapeSession(t, db, uid, sidB, time.Now())

	for _, sid := range []string{sidA, sidB} {
		mustEscapeUnlock(t, db, sbx, uid, sid)
		if !escapeVerify(sbx, uid) {
			t.Fatalf("会话 %s 开锁后实态应为完好", sid)
		}
	}

	if files := escapeBotanyKeyFiles(t, sbx); len(files) != 1 || files[0] != escapeKeyBase(uid) {
		t.Fatalf("沙箱私钥文件 = %v, want 仅 [%s]", files, escapeKeyBase(uid))
	}
	if n := countEscapeLines(t, escapeAuthKeysPath(), escapeComment(uid)); n != 1 {
		t.Fatalf("authorized_keys 中 uid 公钥行数 = %d, want 1", n)
	}
	if n := countEscapeLines(t, escapeSSHConfigPath(sbx), escapeWantIdentity(uid)); n != 1 {
		t.Fatalf("config 中 IdentityFile 行数 = %d, want 1", n)
	}
	st, err := os.Stat(escapeKeyPath(sbx, uid))
	if err != nil {
		t.Fatalf("私钥缺失：%v", err)
	}
	if perm := st.Mode().Perm(); perm != 0600 {
		t.Errorf("私钥权限 = %v, want 0600", perm)
	}
}

// TestEscapeVerifyRequiresAllThree 实态三条件缺一即判关：私钥文件、config 的 IdentityFile 行、
// 宿主 authorized_keys 的 comment 行。
func TestEscapeVerifyRequiresAllThree(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	sid := "0190d5d0-1234-7000-8000-esc00000000a2"
	addEscapeSession(t, db, uid, sid, time.Now())
	mustEscapeUnlock(t, db, sbx, uid, sid)
	if !escapeVerify(sbx, uid) {
		t.Fatal("开锁后实态应为完好")
	}

	// 条件一：沙箱私钥文件缺失
	if err := os.Remove(escapeKeyPath(sbx, uid)); err != nil {
		t.Fatal(err)
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("私钥缺失时应判关")
	}
	mustEscapeUnlock(t, db, sbx, uid, sid)

	// 条件二：config 缺该 IdentityFile 行
	if err := escapeConfigRemove(sbx, uid); err != nil {
		t.Fatal(err)
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("config 缺 IdentityFile 行时应判关")
	}
	mustEscapeUnlock(t, db, sbx, uid, sid)

	// 条件三：宿主 authorized_keys 缺该 comment 行
	if err := escapeAuthRewrite(escapeComment(uid), ""); err != nil {
		t.Fatal(err)
	}
	if escapeVerify(sbx, uid) {
		t.Fatal("authorized_keys 缺 comment 行时应判关")
	}
	mustEscapeUnlock(t, db, sbx, uid, sid)
	if !escapeVerify(sbx, uid) {
		t.Fatal("重建后实态应再次完好")
	}
}

// TestEscapeStateClearsResidue 沙箱重建（私钥与 config 行都没了、宿主还留着公钥行）后，
// 读态为关且残留被清干净；读态不写审计（审计只记用户的显式操作）。
func TestEscapeStateClearsResidue(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	sid := "0190d5d0-1234-7000-8000-esc00000000c1"
	addEscapeSession(t, db, uid, sid, time.Now())
	mustEscapeUnlock(t, db, sbx, uid, sid)

	if err := os.Remove(escapeKeyPath(sbx, uid)); err != nil {
		t.Fatal(err)
	}
	if err := escapeConfigRemove(sbx, uid); err != nil {
		t.Fatal(err)
	}
	if unlocked, _ := escapeState(uid); unlocked {
		t.Fatal("实态失真后读态应为关")
	}
	if escapeAuthHas(escapeComment(uid)) {
		t.Fatal("失真后宿主公钥行应被清除")
	}
	if n := countEscapeLines(t, escapeSSHConfigPath(sbx), escapeKeyPrefix); n != 0 {
		t.Fatalf("失真后 config 仍残留 %d 行 botany 钥匙条目", n)
	}
	if rows := escapeAuditRows(t, db, uid); len(rows) != 1 || rows[0].Action != "unlock" {
		t.Fatalf("读态校准不应写审计：%+v", rows)
	}

	// 再开锁：实态恢复完好，幂等不重复写审计
	mustEscapeUnlock(t, db, sbx, uid, sid)
	if unlocked, _ := escapeState(uid); !unlocked {
		t.Fatal("重新开锁后读态应为开")
	}
}

// TestEscapeSweepLegacy 旧版按会话派生的遗留钥匙（私钥文件、公钥行、config 行）被清扫，
// 该用户的新钥匙命名与实态不受影响。
func TestEscapeSweepLegacy(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	clearLoginCacheOnCleanup(t)
	sid := "0190d5d0-1234-7000-8000-esc00000000d1"
	addEscapeSession(t, db, uid, sid, time.Now())
	mustEscapeUnlock(t, db, sbx, uid, sid)

	legacySuffix := "0190d5d0legacy"
	legacyBase := escapeKeyPrefix + legacySuffix
	legacyComment := escapeCommentPrefix + legacySuffix
	legacyKeyPath := filepath.Join(sbx, ".ssh", legacyBase)
	if err := os.WriteFile(legacyKeyPath, []byte("legacy-priv"), 0600); err != nil {
		t.Fatal(err)
	}
	// 在既有 authorized_keys 末尾追加旧格式公钥行（comment 为 botany-escape:<会话派生后缀>）
	authData, readErr := os.ReadFile(escapeAuthKeysPath())
	if readErr != nil {
		t.Fatal(readErr)
	}
	legacyPub := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAILegacy " + legacyComment
	if err := os.WriteFile(escapeAuthKeysPath(),
		[]byte(escapeJoinLines(strings.TrimSuffix(string(authData), "\n"), legacyPub)), 0600); err != nil {
		t.Fatal(err)
	}

	cfg, err := os.ReadFile(escapeSSHConfigPath(sbx))
	if err != nil {
		t.Fatal(err)
	}
	legacyIdentity := "    IdentityFile ~/.ssh/" + legacyBase
	if err := os.WriteFile(escapeSSHConfigPath(sbx),
		[]byte(escapeJoinLines(strings.TrimSuffix(string(cfg), "\n"), legacyIdentity)), 0600); err != nil {
		t.Fatal(err)
	}

	n, err := escapeSweepLegacy(workDir)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if n != 3 {
		t.Fatalf("清理条数 = %d, want 3（私钥文件 + 公钥行 + config 行）", n)
	}
	if _, err := os.Stat(legacyKeyPath); !os.IsNotExist(err) {
		t.Fatal("遗留私钥文件应被删除")
	}
	if n := countEscapeLines(t, escapeAuthKeysPath(), legacyComment); n != 0 {
		t.Fatalf("遗留公钥行仍残留 %d 行", n)
	}
	if n := countEscapeLines(t, escapeSSHConfigPath(sbx), legacyBase); n != 0 {
		t.Fatalf("遗留 IdentityFile 行仍残留 %d 行", n)
	}

	// 用户级新钥匙不受影响
	if !escapeVerify(sbx, uid) {
		t.Fatal("清扫后用户级钥匙实态应完好")
	}
	if files := escapeBotanyKeyFiles(t, sbx); len(files) != 1 || files[0] != escapeKeyBase(uid) {
		t.Fatalf("清扫后私钥文件 = %v, want 仅 [%s]", files, escapeKeyBase(uid))
	}
	if n := countEscapeLines(t, escapeSSHConfigPath(sbx), escapeWantIdentity(uid)); n != 1 {
		t.Fatalf("清扫后 IdentityFile 行数 = %d, want 1", n)
	}
}

// TestEscapeConfigLoopbackAliases 沙箱 ssh config 的回环块覆盖全部回环别名：
// 新建块写全别名；已存在的 "Host localhost" 块把缺失别名并入该 Host 行，块内其余行原样保留；重复调用幂等。
func TestEscapeConfigLoopbackAliases(t *testing.T) {
	_, sbx, uid := setupEscapeEnv(t)
	path := escapeSSHConfigPath(sbx)

	// 新建块：没有 config 时块头直接写全别名
	if err := escapeConfigAdd(sbx, uid); err != nil {
		t.Fatalf("config add（新建块）: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 || lines[0] != escapeHostHeader() || lines[1] != escapeIdentityLine(uid) {
		t.Fatalf("新建块内容 = %q, want [%q %q]", lines, escapeHostHeader(), escapeWantIdentity(uid))
	}

	// 已存在块：把缺失别名并入 Host 行，HostName / User 原样保留
	legacy := escapeJoinLines(
		"Host localhost",
		"    HostName localhost",
		"    User dev",
	)
	if err := os.WriteFile(path, []byte(legacy), 0600); err != nil {
		t.Fatal(err)
	}
	if err := escapeConfigAdd(sbx, uid); err != nil {
		t.Fatalf("config add（合并别名）: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := escapeJoinLines(
		escapeHostHeader(),
		"    HostName localhost",
		"    User dev",
		escapeIdentityLine(uid),
	)
	if got := string(data); got != want {
		t.Fatalf("合并后 config =\n%s\nwant:\n%s", got, want)
	}

	// 幂等：再调一次内容不变
	if err := escapeConfigAdd(sbx, uid); err != nil {
		t.Fatalf("config add（幂等）: %v", err)
	}
	againData, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(againData) != want {
		t.Fatalf("重复调用后 config 变化：\n%s", againData)
	}

	// 移除 IdentityFile 行后块头仍保留全别名
	if err := escapeConfigRemove(sbx, uid); err != nil {
		t.Fatalf("config remove: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := countEscapeLines(t, path, escapeKeyPrefix); n != 0 {
		t.Fatalf("移除后仍残留 %d 行 IdentityFile", n)
	}
	if !strings.HasPrefix(string(data), escapeHostHeader()+"\n") {
		t.Fatalf("移除后块头应保留全别名：\n%s", data)
	}
}

// TestEscapeAudit unlock / lock 各写一行 escape_audit，user_id 与 session_id 均落对；
// 幂等调用不重复写。
func TestEscapeAudit(t *testing.T) {
	db, sbx, uid := setupEscapeEnv(t)
	sid := "0190d5d0-1234-7000-8000-esc00000000f1"
	addEscapeSession(t, db, uid, sid, time.Now())

	mustEscapeUnlock(t, db, sbx, uid, sid)
	rows := escapeAuditRows(t, db, uid)
	if len(rows) != 1 {
		t.Fatalf("unlock 后审计行数 = %d, want 1：%+v", len(rows), rows)
	}
	got := rows[0]
	if got.UserID != uid || got.SessionID != sid || got.Action != "unlock" ||
		got.Reason != "" || got.Comment != escapeComment(uid) {
		t.Fatalf("unlock 审计行 = %+v", got)
	}

	// 幂等：实态已完好时再 unlock 不写审计
	mustEscapeUnlock(t, db, sbx, uid, sid)
	if rows := escapeAuditRows(t, db, uid); len(rows) != 1 {
		t.Fatalf("幂等 unlock 后审计行数 = %d, want 1", len(rows))
	}

	mustEscapeLock(t, db, sbx, uid, sid, "user")
	rows = escapeAuditRows(t, db, uid)
	if len(rows) != 2 {
		t.Fatalf("lock 后审计行数 = %d, want 2", len(rows))
	}
	got = rows[1]
	if got.UserID != uid || got.SessionID != sid || got.Action != "lock" || got.Reason != "user" {
		t.Fatalf("lock 审计行 = %+v", got)
	}

	// 幂等：实态已无钥匙时再 lock 不写审计
	mustEscapeLock(t, db, sbx, uid, sid, "user")
	if rows := escapeAuditRows(t, db, uid); len(rows) != 2 {
		t.Fatalf("幂等 lock 后审计行数 = %d, want 2", len(rows))
	}
}
