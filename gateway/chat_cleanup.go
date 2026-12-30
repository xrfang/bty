package gateway

import (
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// chatChannelTTL 是频道保留期：最后一条消息（空频道用 created）起 30 天。
const chatChannelTTL = 30 * 86400

// chatDeleteChannel 整频道删除：channels + channel_members + channel_messages + message_mentions。
// 必须整删而非只删消息行：seq 由 MAX(seq)+1 现算，只删消息会让新消息从 1 重新编号，
// 客户端 localStorage 水位线仍是旧大数，会永久认为"没有新消息"。
func chatDeleteChannel(id string) {
	tx, err := gwDB().Begin()
	act.Assert(err)
	defer tx.Rollback()
	for _, stmt := range []string{
		`DELETE FROM message_mentions WHERE channel_id=?`,
		`DELETE FROM channel_messages WHERE channel_id=?`,
		`DELETE FROM channel_members WHERE channel_id=?`,
		`DELETE FROM channels WHERE id=?`,
	} {
		_, err := tx.Exec(stmt, id)
		act.Assert(err)
	}
	act.Assert(tx.Commit())
}

// chatCleanupExpired 删除 30 天无新消息的频道，返回删除的频道数。
func chatCleanupExpired(now int64) int {
	cutoff := now - chatChannelTTL
	rows := dbop.Query(gwDB(), `
		SELECT c.id FROM channels c
		WHERE COALESCE((SELECT MAX(created) FROM channel_messages g WHERE g.channel_id=c.id), c.created) < ?`, cutoff)
	var ids []string
	for rows.Next() {
		var id string
		act.Assert(rows.Scan(&id))
		ids = append(ids, id)
	}
	act.Assert(rows.Err())
	rows.Close()
	for _, id := range ids {
		chatDeleteChannel(id)
	}
	return len(ids)
}

// startChatCleanup 启动每小时一次的 30 天频道清理（沿用 device/handshake 清理的既有模式）。
func startChatCleanup() {
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			chatCleanupExpired(time.Now().Unix())
		}
	}()
}
