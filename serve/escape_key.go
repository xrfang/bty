package serve

import (
	"crypto/ed25519"
	"crypto/rand"
	"database/sql"
	"encoding/pem"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"go.xrfang.cn/act"
	"golang.org/x/crypto/ssh"
)

const (
	escapeCommentPrefix = "botany-escape:"
	escapeKeyPrefix     = "id_ed25519_botany_"
)

// escapeLoopbackAliases 是沙箱 ssh config 回环块必须覆盖的主机别名。
var escapeLoopbackAliases = []string{"localhost", "127.0.0.1", "::1"}

// escapeHostHome 返回运行 bty 的 OS 用户家目录；测试可覆盖。
var escapeHostHome = func() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// escapeAuthKeysPath 宿主侧 authorized_keys 路径。
func escapeAuthKeysPath() string {
	return filepath.Join(escapeHostHome(), ".ssh", "authorized_keys")
}

// escapeComment 是该用户公钥在宿主 authorized_keys 中的唯一标识（用户级，全库恒定一行）。
func escapeComment(uid uint64) string {
	return escapeCommentPrefix + "uid=" + strconv.FormatUint(uid, 10)
}

// escapeKeyBase 是沙箱内私钥文件名：每用户恒一把钥匙，多会话共享。
func escapeKeyBase(uid uint64) string {
	return escapeKeyPrefix + "uid" + strconv.FormatUint(uid, 10)
}

func escapeKeyPath(sandboxDir string, uid uint64) string {
	return filepath.Join(sandboxDir, ".ssh", escapeKeyBase(uid))
}

func escapeSSHConfigPath(sandboxDir string) string {
	return filepath.Join(sandboxDir, ".ssh", "config")
}

// escapeIdentityLine 是沙箱 ssh config 中的 IdentityFile 行。
func escapeIdentityLine(uid uint64) string {
	return "    IdentityFile ~/.ssh/" + escapeKeyBase(uid)
}

// escapeAuthHas 判定宿主 authorized_keys 中是否含该 comment 的公钥行。
// 按行尾字段（comment）精确比对，避免 uid=1 误命中 uid=12 这类前缀包含。
func escapeAuthHas(comment string) bool {
	data, err := os.ReadFile(escapeAuthKeysPath())
	if err != nil {
		return false
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		if f := strings.Fields(l); len(f) >= 2 && f[len(f)-1] == comment {
			return true
		}
	}
	return false
}

// escapeAuthRewrite 重写 authorized_keys：剔除该 comment 的行后按需追加 line。
func escapeAuthRewrite(comment, line string) (err error) {
	defer act.Catch(&err)
	path := escapeAuthKeysPath()
	act.Assert(os.MkdirAll(filepath.Dir(path), 0700))
	var kept []string
	if data, err := os.ReadFile(path); !os.IsNotExist(err) {
		act.Assert(err)
		for l := range strings.SplitSeq(string(data), "\n") {
			f := strings.Fields(l)
			if strings.TrimSpace(l) == "" {
				continue
			}
			if len(f) >= 2 && f[len(f)-1] == comment {
				continue
			}
			kept = append(kept, l)
		}
	}
	if line != "" {
		kept = append(kept, line)
	}
	body := ""
	if len(kept) > 0 {
		body = strings.Join(kept, "\n") + "\n"
	}
	act.Assert(os.WriteFile(path, []byte(body), 0600))
	return nil
}

// escapeHostLocalhostIndex 返回回环块首行下标（Host 行字段含 localhost / 127.0.0.1 / ::1 之一），
// 不存在返回 -1。
func escapeHostLocalhostIndex(lines []string) int {
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) < 2 || !strings.EqualFold(f[0], "Host") {
			continue
		}
		for _, a := range escapeLoopbackAliases {
			if slices.Contains(f[1:], a) {
				return i
			}
		}
	}
	return -1
}

// escapeHostLineWithAliases 把缺失的回环别名并入既有 Host 行，其余字段顺序原样保留。
func escapeHostLineWithAliases(line string) string {
	f := strings.Fields(line)
	keyword := "Host"
	if len(f) > 0 {
		keyword = f[0]
	}
	have := f[1:]
	for _, a := range escapeLoopbackAliases {
		if !slices.Contains(have, a) {
			have = append(have, a)
		}
	}
	return keyword + " " + strings.Join(have, " ")
}

// escapeConfigAdd 在沙箱 ssh config 的回环块内补齐该用户 IdentityFile 行；
// 新建块时块头覆盖全部回环别名，已存在块则把缺失别名并入该 Host 行。
func escapeConfigAdd(sandboxDir string, uid uint64) (err error) {
	defer act.Catch(&err)
	path := escapeSSHConfigPath(sandboxDir)
	act.Assert(os.MkdirAll(filepath.Dir(path), 0700))
	data, err := os.ReadFile(path)
	if !os.IsNotExist(err) {
		act.Assert(err)
	}
	want := escapeIdentityLine(uid)
	lines := []string{}
	for l := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(l) == strings.TrimSpace(want) {
			continue
		}
		lines = append(lines, l)
	}
	// 去掉尾部空行，避免追加时产生空块
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	if idx := escapeHostLocalhostIndex(lines); idx < 0 {
		lines = append(lines, "Host "+strings.Join(escapeLoopbackAliases, " "), want)
	} else {
		lines[idx] = escapeHostLineWithAliases(lines[idx])
		end := len(lines)
		for i := idx + 1; i < len(lines); i++ {
			f := strings.Fields(lines[i])
			if len(f) > 0 && strings.EqualFold(f[0], "Host") {
				end = i
				break
			}
		}
		lines = append(lines[:end], append([]string{want}, lines[end:]...)...)
	}
	act.Assert(os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0600))
	return nil
}

// escapeConfigRemove 移除沙箱 ssh config 中该用户的 IdentityFile 行（块本身保留）。
func escapeConfigRemove(sandboxDir string, uid uint64) (err error) {
	defer act.Catch(&err)
	path := escapeSSHConfigPath(sandboxDir)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	act.Assert(err)
	base := escapeKeyBase(uid)
	kept := []string{}
	for l := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(l, base) {
			continue
		}
		kept = append(kept, l)
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	body := ""
	if len(kept) > 0 {
		body = strings.Join(kept, "\n") + "\n"
	}
	act.Assert(os.WriteFile(path, []byte(body), 0600))
	return nil
}

// escapePurge 清掉该用户在宿主与沙箱两侧的全部钥匙痕迹（不写审计）。
func escapePurge(sandboxDir string, uid uint64) (err error) {
	defer act.Catch(&err)
	act.Assert(escapeAuthRewrite(escapeComment(uid), ""))
	if err := os.Remove(escapeKeyPath(sandboxDir, uid)); !os.IsNotExist(err) {
		act.Assert(err)
	}
	act.Assert(escapeConfigRemove(sandboxDir, uid))
	return nil
}

// escapeInsert 写一条审计记录（表 escape_audit）。
func escapeInsert(db *sql.DB, uid uint64, sid, action, reason, detail string) error {
	_, err := db.Exec(`INSERT INTO escape_audit (user_id, session_id, action, reason, key_comment, detail)
		VALUES (?, ?, ?, ?, ?, ?)`, uid, sid, action, reason, escapeComment(uid), detail)
	return err
}

// escapeVerify 以实态为准，三条件同时成立才算开锁：
// 沙箱私钥文件存在、沙箱 ssh config 含该 IdentityFile 行、宿主 authorized_keys 含该 comment 行。
func escapeVerify(sandboxDir string, uid uint64) bool {
	st, err := os.Stat(escapeKeyPath(sandboxDir, uid))
	if err != nil || st.IsDir() {
		return false
	}
	data, err := os.ReadFile(escapeSSHConfigPath(sandboxDir))
	if err != nil {
		return false
	}
	want := strings.TrimSpace(escapeIdentityLine(uid))
	for l := range strings.SplitSeq(string(data), "\n") {
		if strings.TrimSpace(l) == want {
			if escapeAuthHas(escapeComment(uid)) {
				return true
			}
			return false
		}
	}
	return false
}

// escapeUnlock 为该用户注入一把 ed25519 钥匙（私钥只落沙箱，宿主只留公钥）。
// 实态已完好时幂等返回；实态失真则先清干净再重建，避免残留与重复行。
func escapeUnlock(db *sql.DB, sandboxDir string, uid uint64, sid string) (err error) {
	defer act.Catch(&err)
	if escapeVerify(sandboxDir, uid) {
		return nil
	}
	act.Assert(escapePurge(sandboxDir, uid))
	var pub ed25519.PublicKey
	var priv ed25519.PrivateKey
	act.Ensure(ed25519.GenerateKey(rand.Reader)).Scan(&pub, &priv)
	comment := escapeComment(uid)
	block := act.Ensure(ssh.MarshalPrivateKey(priv, comment)).Get[*pem.Block](0)
	sshPub := act.Ensure(ssh.NewPublicKey(pub)).Get[ssh.PublicKey](0)
	act.Assert(os.MkdirAll(filepath.Join(sandboxDir, ".ssh"), 0700))
	// 私钥只落沙箱，宿主侧不写盘
	act.Assert(os.WriteFile(escapeKeyPath(sandboxDir, uid), pem.EncodeToMemory(block), 0600))
	act.Assert(escapeConfigAdd(sandboxDir, uid))
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(sshPub))) + " " + comment
	act.Assert(escapeAuthRewrite(comment, line))
	return escapeInsert(db, uid, sid, "unlock", "", "")
}

// escapeLock 回收该用户的钥匙；幂等：实态本就无钥匙时只清残留，不写审计。
func escapeLock(db *sql.DB, sandboxDir string, uid uint64, sid, reason string) error {
	was := escapeVerify(sandboxDir, uid)
	if err := escapePurge(sandboxDir, uid); err != nil {
		return err
	}
	if !was {
		return nil
	}
	return escapeInsert(db, uid, sid, "lock", reason, "")
}

// escapeSweepLegacyAuthorizedKeys 删宿主 authorized_keys 中其它会话 comment 的遗留行，返回删除行数。
func escapeSweepLegacyAuthorizedKeys(uid uint64) (int, error) {
	path := escapeAuthKeysPath()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	mine := escapeComment(uid)
	kept := []string{}
	removed := 0
	for l := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(l)
		if len(f) >= 2 {
			if c := f[len(f)-1]; strings.HasPrefix(c, escapeCommentPrefix) && c != mine {
				removed++
				continue
			}
		}
		if strings.TrimSpace(l) == "" {
			continue
		}
		kept = append(kept, l)
	}
	if removed == 0 {
		return 0, nil
	}
	body := ""
	if len(kept) > 0 {
		body = strings.Join(kept, "\n") + "\n"
	}
	return removed, os.WriteFile(path, []byte(body), 0600)
}

// escapeSweepLegacyConfig 删沙箱 ssh config 中其它会话的 IdentityFile 遗留行，返回删除行数。
func escapeSweepLegacyConfig(sandboxDir string, uid uint64) (int, error) {
	path := escapeSSHConfigPath(sandboxDir)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	mine := strings.TrimSpace(escapeIdentityLine(uid))
	kept := []string{}
	removed := 0
	for l := range strings.SplitSeq(string(data), "\n") {
		if strings.Contains(l, escapeKeyPrefix) && strings.TrimSpace(l) != mine {
			removed++
			continue
		}
		kept = append(kept, l)
	}
	if removed == 0 {
		return 0, nil
	}
	for len(kept) > 0 && strings.TrimSpace(kept[len(kept)-1]) == "" {
		kept = kept[:len(kept)-1]
	}
	body := ""
	if len(kept) > 0 {
		body = strings.Join(kept, "\n") + "\n"
	}
	return removed, os.WriteFile(path, []byte(body), 0600)
}

// escapeSweepLegacyUser 清掉单个用户沙箱里非本用户命名的私钥文件、宿主公钥行与 config 行。
func escapeSweepLegacyUser(sandboxDir string, uid uint64) (int, error) {
	base := escapeKeyBase(uid)
	n := 0
	matches, err := filepath.Glob(filepath.Join(sandboxDir, ".ssh", escapeKeyPrefix+"*"))
	if err != nil {
		return 0, err
	}
	for _, p := range matches {
		if filepath.Base(p) == base {
			continue
		}
		if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
			return n, err
		}
		n++
	}
	k, err := escapeSweepLegacyAuthorizedKeys(uid)
	n += k
	if err != nil {
		return n, err
	}
	k, err = escapeSweepLegacyConfig(sandboxDir, uid)
	return n + k, err
}

// escapeSweepLegacy 清理 <dir>/users/*/sandbox 下按会话派生的遗留钥匙，
// 使每用户只剩自己的用户级钥匙；返回清理条数，单用户失败不中断整体。
func escapeSweepLegacy(dir string) (int, error) {
	uidOf := map[string]uint64{}
	if db := cf.DB(); db != nil {
		rows, err := db.Query(`SELECT id, login FROM users`)
		if err != nil {
			return 0, err
		}
		for rows.Next() {
			var id uint64
			var login string
			if err := rows.Scan(&id, &login); err != nil {
				continue
			}
			uidOf[login] = id
		}
		rows.Close()
	}
	entries, err := os.ReadDir(filepath.Join(dir, "users"))
	if err != nil {
		if os.IsNotExist(err) {
			return 0, nil
		}
		return 0, err
	}
	n := 0
	var firstErr error
	for _, e := range entries {
		uid, ok := uidOf[e.Name()]
		if !e.IsDir() || !ok {
			continue
		}
		sandboxDir := filepath.Join(dir, "users", e.Name(), "sandbox")
		k, err := escapeSweepLegacyUser(sandboxDir, uid)
		n += k
		if err != nil && firstErr == nil {
			firstErr = fmt.Errorf("清理用户 %s 遗留钥匙失败：%w", e.Name(), err)
		}
	}
	return n, firstErr
}
