package serve

import (
	"encoding/json"
	"time"

	"go.xrfang.cn/dbop/v2"
	"uuid"
)

// 通知级别：2=重要（需确认，banner 展示）, 1=普通（仅通知中心列表）
const (
	notifImportant = 2
	notifNormal    = 1
)

// Notification 是收件箱里的一条通知。
type Notification struct {
	Ident   string `json:"ident"`
	Head    string `json:"head"`
	Body    string `json:"body"`
	Level   int    `json:"level"`
	Class   string `json:"class"`
	Created int64  `json:"created"`
	Expires *int64 `json:"expires,omitempty"`
}

// PublishNotification 发布一条通知：给每个用户插一行（fan-out），正式的内部发布入口。
// ident 为业务消息 ID：相同 ident 再次发布时取代所有用户的旧行；为空则生成 UUID
// （一次性消息，永不取代）。expires 零值表示永不过期。
func PublishNotification(ident, head, body string, level int, class string, expires time.Time) error {
	var uids []uint64
	rows := dbop.Query(cf.DB(), `SELECT id FROM users`)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		uids = append(uids, uint64(r.Int("id")))
		return true
	})
	return PublishNotificationTo(uids, ident, head, body, level, class, expires)
}

// PublishNotificationTo 定向发布：只给 uids 里的用户插行并实时推送；uids 为空时
// 不落库、不推送（调用方自行决定静默语义）。ident 为空自动生成；同 ident 旧行
// （所有用户）先删除，与全体 fan-out 的取代语义一致。expires 零值表示永不过期。
func PublishNotificationTo(uids []uint64, ident, head, body string, level int, class string, expires time.Time) error {
	db := cf.DB()
	if ident == "" {
		ident = uuid.NewV7().String()
	}
	// 取代：同 ident 的旧行（所有用户）先删除
	dbop.Exec(db, `DELETE FROM notifications WHERE ident=?`, ident)
	var exp any
	if !expires.IsZero() {
		exp = expires.UTC().Unix()
	}
	created := time.Now().Unix()
	for _, uid := range uids {
		dbop.Exec(db, `INSERT INTO notifications (ident, target, head, body, level, class, created, expires)
			VALUES (?,?,?,?,?,?,?,?)`,
			ident, uid, head, body, level, class, created, exp)
	}
	// 实时推送：在线用户经 /ws/notify 立即收到；推送失败仅摘除连接，不影响发布结果。
	if len(uids) > 0 {
		n := Notification{Ident: ident, Head: head, Body: body, Level: level, Class: class, Created: created}
		if e, ok := exp.(int64); ok {
			n.Expires = &e
		}
		if payload, err := json.Marshal(n); err == nil {
			for _, uid := range uids {
				pushToUser(uid, payload)
			}
		}
	}
	return nil
}

// notifyResult 按执行结果色发布通知。level 已收敛为内部概念：一律 notifImportant
// （banner 展示），用户确认/关闭后由 notifOp 降为 notifNormal。
// class 与 tasks.result_class 同值，前端通知中心按这三个保留值着色。
// expires 统一设为 48h 后，到期由现有惰性清理回收。
func notifyResult(class, head, body string) error {
	return PublishNotification("", head, body, notifImportant, class, time.Now().Add(48*time.Hour))
}

// notifyResultTo 定向发布：只发给 uids 里的用户（私有定时任务只发创建者）。
func notifyResultTo(class, head, body string, uids []uint64) error {
	return PublishNotificationTo(uids, "", head, body, notifImportant, class, time.Now().Add(48*time.Hour))
}

// PublishUpgradeNotice 升级完成后按角色与是否动库发回退提示：管理员含备份目录与回退手册，
// 普通用户仅告知可联系管理员回退。固定 ident，重复升级时取代旧消息；48 小时后过期。
func PublishUpgradeNotice(backupDir string, dbChanged bool) error {
	db := cf.DB()
	const ident = "upgrade-rollback"
	now := time.Now()
	exp := now.UTC().Add(48 * time.Hour).Unix()
	created := now.Unix()
	dbop.Exec(db, `DELETE FROM notifications WHERE ident=?`, ident)
	rows := dbop.Query(db, `SELECT id, admin FROM users`)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		head, body := "系统已完成升级", "本次升级未变更数据结构。如使用中遇到异常，请联系管理员，可按备份回退至上一版本。"
		if r.Int("admin") != 0 {
			if dbChanged {
				head = "系统已升级，数据库已更新"
				body = "升级前的数据库已备份到：" + backupDir + "\n如需回退，请按该目录下 rollback.md 中的步骤操作；确认系统运行正常后可删除该备份目录。"
			} else {
				body = "本次升级未变更数据结构。升级前的旧程序已备份到：" + backupDir + "\n如需回退，请按该目录下 rollback.md 中的步骤操作；确认系统运行正常后可删除该备份目录。"
			}
		}
		dbop.Exec(db, `INSERT INTO notifications (ident, target, head, body, level, class, created, expires)
			VALUES (?,?,?,?,?,?,?,?)`,
			ident, r.Int("id"), head, body, notifImportant, "warning", created, exp)
		return true
	})
	return nil
}

// notifInboxWhere 是收件箱的 WHERE 部分（不含 ORDER BY，便于单条操作追加条件）。
const notifInboxWhere = `SELECT ident, head, body, level, class, created, expires
	FROM notifications
	WHERE target=? AND (expires IS NULL OR expires > ?)`

// notifInboxQuery 返回指定用户可见（未过期）的通知行。
const notifInboxQuery = notifInboxWhere + ` ORDER BY created DESC, rowid DESC`

// InboxNotifications 返回当前用户的收件箱。读取时顺带做惰性过期清理。
func InboxNotifications(uid uint64) []Notification {
	db := cf.DB()
	now := time.Now().Unix()
	// 惰性过期清理：读时顺带删除已过期行
	dbop.Exec(db, `DELETE FROM notifications WHERE expires IS NOT NULL AND expires <= ?`, now)
	var out []Notification
	rows := dbop.Query(db, notifInboxQuery, uid, now)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		n := Notification{
			Ident:   r.Str("ident"),
			Head:    r.Str("head"),
			Body:    r.Str("body"),
			Level:   int(r.Int("level")),
			Class:   r.Str("class"),
			Created: r.Int("created"),
		}
		if e := r.NInt("expires"); e.Valid {
			n.Expires = &e.Int64
		}
		out = append(out, n)
		return true
	})
	return out
}

// notifOp 对单条通知执行用户级 read（confirm=true）或 dismiss（confirm=false）：
//   - level 2 降为 1（确认/关闭均降级）
//   - level 1 无降级：confirm 无变化；dismiss 直接删除
//
// 返回是否找到该用户的目标行。
func notifOp(ident string, uid uint64, confirm bool) bool {
	db := cf.DB()
	r := dbop.QueryRow(db, notifInboxWhere+` AND ident=?`, uid, time.Now().Unix(), ident)
	if r == nil {
		return false
	}
	level := int(r.Int("level"))
	if confirm && level == notifNormal {
		return true // 普通通知无降级，确认无变化
	}
	if level == notifImportant {
		dbop.Exec(db, `UPDATE notifications SET level=? WHERE ident=? AND target=?`, notifNormal, ident, uid)
		return true
	}
	// level 1 关闭：直接删除
	dbop.Exec(db, `DELETE FROM notifications WHERE ident=? AND target=?`, ident, uid)
	return true
}

// ReadNotification 确认一条通知（重要通知 level 2→1）。
func ReadNotification(ident string, uid uint64) bool {
	return notifOp(ident, uid, true)
}

// DismissNotification 关闭一条通知（level 2→1；level 1 直接删除）。
func DismissNotification(ident string, uid uint64) bool {
	return notifOp(ident, uid, false)
}

// MarkAllNotificationsRead 全部已读：当前用户所有通知 level 置为 1。
func MarkAllNotificationsRead(uid uint64) {
	dbop.Exec(cf.DB(), `UPDATE notifications SET level=? WHERE target=? AND level>?`, notifNormal, uid, notifNormal)
}

// DeleteNotification 删除一条通知：不管 level 直接物理删除。
func DeleteNotification(ident string, uid uint64) bool {
	db := cf.DB()
	r := dbop.QueryRow(db, notifInboxWhere+` AND ident=?`, uid, time.Now().Unix(), ident)
	if r == nil {
		return false
	}
	dbop.Exec(db, `DELETE FROM notifications WHERE ident=? AND target=?`, ident, uid)
	return true
}
