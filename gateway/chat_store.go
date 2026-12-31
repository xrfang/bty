package gateway

import (
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// chatWriteMu 串行化消息写入，保证同频道 seq 分配（MAX(seq)+1）在并发下唯一递增。
// gateway 单进程部署，进程内互斥即可；表主键 (channel_id, seq) 作为最后防线。
var chatWriteMu sync.Mutex

// chatChannel 是频道列表项。
type chatChannel struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Memo        string `json:"memo"`
	Created     int64  `json:"created"`
	MemberCount int64  `json:"member_count"`
	MaxSeq      int64  `json:"max_seq"`
	LastTime    int64  `json:"last_time"`
}

// chatMember 是成员/候选参与者视图。login/owner/auth_agent 为 null 表示不适用。
// External 仅对 agent 参与者有意义：owner 对应 agents.data_port<0（外部 agent）。
type chatMember struct {
	UUID      string  `json:"uuid"`
	Nickname  string  `json:"nickname"`
	Login     *string `json:"login"`
	Owner     *string `json:"owner"`
	AuthAgent *string `json:"auth_agent"`
	External  bool    `json:"external"`
}

// chatMessage 是消息视图（内嵌发送者展示信息）。
type chatMessage struct {
	UUID           string   `json:"uuid"`
	Seq            int64    `json:"seq"`
	Sender         string   `json:"sender"`
	SenderNickname string   `json:"sender_nickname"`
	SenderIsAgent  bool     `json:"sender_is_agent"`
	Created        int64    `json:"created"`
	Content        string   `json:"content"`
	Mentions       []string `json:"mentions"`
}

// nullableStr 把 NULL 映射为 nil，非 NULL 映射为指针。
func nullableStr(rec dbop.Record, field string) *string {
	if ns := rec.NStr(field); ns.Valid {
		s := ns.String
		return &s
	}
	return nil
}

// chatChannelExists 判断频道是否存在。
func chatChannelExists(id string) bool {
	return dbop.QueryRow(gwDB(), `SELECT 1 FROM channels WHERE id=?`, id) != nil
}

// chatChannelByID 取单个频道（含 member_count / max_seq / last_time）；不存在返回 nil。
func chatChannelByID(id string) *chatChannel {
	rec := dbop.QueryRow(gwDB(), `
		SELECT c.id, c.name, COALESCE(c.memo,'') AS memo, c.created,
		       (SELECT COUNT(*) FROM channel_members m WHERE m.channel_id=c.id) AS member_count,
		       COALESCE((SELECT MAX(seq) FROM channel_messages g WHERE g.channel_id=c.id),0) AS max_seq,
		       COALESCE((SELECT MAX(created) FROM channel_messages g WHERE g.channel_id=c.id), c.created) AS last_time
		FROM channels c WHERE c.id=?`, id)
	if rec == nil {
		return nil
	}
	return &chatChannel{
		ID:          rec.Str("id"),
		Name:        rec.Str("name"),
		Memo:        rec.Str("memo"),
		Created:     rec.Int("created"),
		MemberCount: rec.Int("member_count"),
		MaxSeq:      rec.Int("max_seq"),
		LastTime:    rec.Int("last_time"),
	}
}

// chatListChannels 列出 participantUUID 已加入的频道（显示过滤，非 ACL），
// 按 last_time 倒序（空频道用 created 参与排序）。
func chatListChannels(participantUUID string) []chatChannel {
	rows := dbop.Query(gwDB(), `
		SELECT c.id, c.name, COALESCE(c.memo,'') AS memo, c.created,
		       (SELECT COUNT(*) FROM channel_members m WHERE m.channel_id=c.id) AS member_count,
		       COALESCE((SELECT MAX(seq) FROM channel_messages g WHERE g.channel_id=c.id),0) AS max_seq,
		       COALESCE((SELECT MAX(created) FROM channel_messages g WHERE g.channel_id=c.id), c.created) AS last_time
		FROM channels c
		JOIN channel_members cm ON cm.channel_id=c.id
		WHERE cm.participant_uuid=?
		ORDER BY last_time DESC, c.created DESC`, participantUUID)
	defer rows.Close()
	out := []chatChannel{}
	for rows.Next() {
		var ch chatChannel
		act.Assert(rows.Scan(&ch.ID, &ch.Name, &ch.Memo, &ch.Created, &ch.MemberCount, &ch.MaxSeq, &ch.LastTime))
		out = append(out, ch)
	}
	act.Assert(rows.Err())
	return out
}

// chatChannelMembers 返回频道成员（订阅者）列表。
func chatChannelMembers(channelID string) []chatMember {
	rows := dbop.Query(gwDB(), `
		SELECT p.uuid, p.nickname, p.auth_login, p.owner, p.auth_agent,
		       COALESCE((SELECT a.data_port FROM agents a WHERE a.name=p.owner), 0) < 0 AS external
		FROM channel_members m JOIN participants p ON p.uuid=m.participant_uuid
		WHERE m.channel_id=? ORDER BY m.joined ASC`, channelID)
	defer rows.Close()
	out := []chatMember{}
	for rows.Next() {
		var uuid, nickname string
		var login, owner, authAgent *string
		var external int
		act.Assert(rows.Scan(&uuid, &nickname, &login, &owner, &authAgent, &external))
		out = append(out, chatMember{UUID: uuid, Nickname: nickname, Login: login, Owner: owner, AuthAgent: authAgent, External: external != 0})
	}
	act.Assert(rows.Err())
	return out
}

// chatChannelMemberSet 返回频道成员 uuid 集合（分发器用）。
func chatChannelMemberSet(channelID string) map[string]bool {
	rows := dbop.Query(gwDB(), `SELECT participant_uuid FROM channel_members WHERE channel_id=?`, channelID)
	defer rows.Close()
	set := map[string]bool{}
	for rows.Next() {
		var u string
		act.Assert(rows.Scan(&u))
		set[u] = true
	}
	act.Assert(rows.Err())
	return set
}

// chatAddMember 幂等加入成员（订阅）。
func chatAddMember(channelID, participantUUID string) {
	dbop.Exec(gwDB(), `INSERT OR IGNORE INTO channel_members (channel_id, participant_uuid) VALUES (?,?)`,
		channelID, participantUUID)
}

// chatRemoveMember 幂等移除成员（取消订阅）。
func chatRemoveMember(channelID, participantUUID string) {
	dbop.Exec(gwDB(), `DELETE FROM channel_members WHERE channel_id=? AND participant_uuid=?`,
		channelID, participantUUID)
}

// chatMaxSeq 返回频道当前最大序号（0 表示无消息）。
func chatMaxSeq(channelID string) int64 {
	rec := dbop.QueryRow(gwDB(), `SELECT COALESCE(MAX(seq),0) AS m FROM channel_messages WHERE channel_id=?`, channelID)
	if rec == nil {
		return 0
	}
	return rec.Int("m")
}

// chatOnlineUser 是在线用户视图（owner/login 为 null 表示不适用）。
type chatOnlineUser struct {
	UUID     string  `json:"uuid"`
	Nickname string  `json:"nickname"`
	IsAgent  bool    `json:"is_agent"`
	Owner    *string `json:"owner"`
	Login    *string `json:"login"`
}

// chatParticipantsByUUIDs 按 uuid 集合查参与者展示信息（在线用户 API 用）。
// 不存在的 uuid 自动忽略；按 nickname, uuid 排序保证输出稳定。
func chatParticipantsByUUIDs(uuids []string) []chatOnlineUser {
	out := []chatOnlineUser{}
	if len(uuids) == 0 {
		return out
	}
	placeholders := strings.Repeat("?, ", len(uuids))
	placeholders = placeholders[:len(placeholders)-2]
	args := make([]any, len(uuids))
	for i, u := range uuids {
		args[i] = u
	}
	rows := dbop.Query(gwDB(), `
		SELECT uuid, nickname, owner, auth_login FROM participants
		WHERE uuid IN (`+placeholders+`) ORDER BY nickname, uuid`, args...)
	defer rows.Close()
	for rows.Next() {
		var uuid, nickname string
		var owner, login *string
		act.Assert(rows.Scan(&uuid, &nickname, &owner, &login))
		out = append(out, chatOnlineUser{
			UUID:     uuid,
			Nickname: nickname,
			IsAgent:  owner != nil && *owner != "",
			Owner:    owner,
			Login:    login,
		})
	}
	act.Assert(rows.Err())
	return out
}

// chatParticipantExists 判断参与者是否存在（提及目标校验）。
func chatParticipantExists(u string) bool {
	return dbop.QueryRow(gwDB(), `SELECT 1 FROM participants WHERE uuid=?`, u) != nil
}

// chatInsertMessage 在事务内插入消息、提及关系与成员关系。
// 返回 (目标频道当前 max_seq, 是否真正插入)。uuid 已存在（含跨频道碰撞）时
// 不插入、不分配 seq、不建成员关系，直接返回目标频道当前 max_seq。
func chatInsertMessage(channelID, msgUUID, sender, content string, mentions []string) (int64, bool) {
	chatWriteMu.Lock()
	defer chatWriteMu.Unlock()

	tx, err := gwDB().Begin()
	act.Assert(err)
	defer tx.Rollback()

	// 幂等：uuid 全局唯一，已存在则不再插入。
	var one int
	if err := tx.QueryRow(`SELECT 1 FROM channel_messages WHERE uuid=?`, msgUUID).Scan(&one); err == nil {
		var maxSeq int64
		act.Assert(tx.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM channel_messages WHERE channel_id=?`, channelID).Scan(&maxSeq))
		return maxSeq, false
	}

	var maxSeq int64
	act.Assert(tx.QueryRow(`SELECT COALESCE(MAX(seq),0) FROM channel_messages WHERE channel_id=?`, channelID).Scan(&maxSeq))
	seq := maxSeq + 1
	_, err = tx.Exec(`INSERT INTO channel_messages (channel_id, seq, uuid, sender, content, created) VALUES (?,?,?,?,?,?)`,
		channelID, seq, msgUUID, sender, content, time.Now().Unix())
	act.Assert(err)

	// 发言者自动成为成员（订阅）。
	_, err = tx.Exec(`INSERT OR IGNORE INTO channel_members (channel_id, participant_uuid) VALUES (?,?)`,
		channelID, sender)
	act.Assert(err)
	// 提及关系与被提及者自动成为成员。
	for _, m := range mentions {
		_, err = tx.Exec(`INSERT OR IGNORE INTO message_mentions (channel_id, seq, participant_uuid) VALUES (?,?,?)`,
			channelID, seq, m)
		act.Assert(err)
		_, err = tx.Exec(`INSERT OR IGNORE INTO channel_members (channel_id, participant_uuid) VALUES (?,?)`,
			channelID, m)
		act.Assert(err)
	}
	act.Assert(tx.Commit())
	return seq, true
}

// chatListMessages 按频道内 seq 升序返回消息，并给出 max_seq 与 has_more。
// after>0 为增量（seq>after）；before>0 为历史回补（seq<before）；都为 0 取最新 limit 条。
func chatListMessages(channelID string, after, before int64, limit int) ([]chatMessage, int64, bool) {
	maxSeq := chatMaxSeq(channelID)
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}

	var query string
	var args []any
	ascending := true
	switch {
	case after > 0:
		query = `SELECT uuid, seq, sender, created, content FROM channel_messages
		         WHERE channel_id=? AND seq>? ORDER BY seq ASC LIMIT ?`
		args = []any{channelID, after, limit}
	case before > 0:
		query = `SELECT uuid, seq, sender, created, content FROM channel_messages
		         WHERE channel_id=? AND seq<? ORDER BY seq DESC LIMIT ?`
		args = []any{channelID, before, limit}
		ascending = false
	default:
		query = `SELECT uuid, seq, sender, created, content FROM channel_messages
		         WHERE channel_id=? ORDER BY seq DESC LIMIT ?`
		args = []any{channelID, limit}
		ascending = false
	}

	r := dbop.Query(gwDB(), query, args...)
	type rawMsg struct {
		uuid, sender, content string
		seq, created          int64
	}
	var raw []rawMsg
	for r.Next() {
		var m rawMsg
		act.Assert(r.Scan(&m.uuid, &m.seq, &m.sender, &m.created, &m.content))
		raw = append(raw, m)
	}
	act.Assert(r.Err())
	r.Close()

	// 统一成 seq 升序。
	if !ascending {
		for i, j := 0, len(raw)-1; i < j; i, j = i+1, j-1 {
			raw[i], raw[j] = raw[j], raw[i]
		}
	}

	msgs := make([]chatMessage, 0, len(raw))
	if len(raw) == 0 {
		return msgs, maxSeq, false
	}

	// 批量取发送者展示信息与提及列表。
	minSeq, maxSeqInPage := raw[0].seq, raw[len(raw)-1].seq
	senderInfo := map[string]struct {
		nickname string
		isAgent  bool
	}{}
	{
		rows := dbop.Query(gwDB(), `
			SELECT p.uuid, p.nickname, COALESCE(p.owner,'') AS owner
			FROM participants p WHERE p.uuid IN (
				SELECT DISTINCT sender FROM channel_messages WHERE channel_id=? AND seq BETWEEN ? AND ?
			)`, channelID, minSeq, maxSeqInPage)
		for rows.Next() {
			var u, nick, owner string
			act.Assert(rows.Scan(&u, &nick, &owner))
			senderInfo[u] = struct {
				nickname string
				isAgent  bool
			}{nick, owner != ""}
		}
		act.Assert(rows.Err())
		rows.Close()
	}
	mentionMap := map[int64][]string{}
	{
		rows := dbop.Query(gwDB(), `
			SELECT seq, participant_uuid FROM message_mentions
			WHERE channel_id=? AND seq BETWEEN ? AND ? ORDER BY seq ASC`, channelID, minSeq, maxSeqInPage)
		for rows.Next() {
			var seq int64
			var pu string
			act.Assert(rows.Scan(&seq, &pu))
			mentionMap[seq] = append(mentionMap[seq], pu)
		}
		act.Assert(rows.Err())
		rows.Close()
	}

	for _, m := range raw {
		info := senderInfo[m.sender]
		mentions := mentionMap[m.seq]
		if mentions == nil {
			mentions = []string{}
		}
		msgs = append(msgs, chatMessage{
			UUID:           m.uuid,
			Seq:            m.seq,
			Sender:         m.sender,
			SenderNickname: info.nickname,
			SenderIsAgent:  info.isAgent,
			Created:        m.created,
			Content:        m.content,
			Mentions:       mentions,
		})
	}

	// has_more：after 模式看是否还有更新的消息；否则看是否还有更旧的消息。
	var hasMore bool
	if after > 0 {
		last := msgs[len(msgs)-1].Seq
		hasMore = last < maxSeq
	} else {
		first := msgs[0].Seq
		rec := dbop.QueryRow(gwDB(),
			`SELECT COUNT(*) AS n FROM channel_messages WHERE channel_id=? AND seq<?`, channelID, first)
		hasMore = rec != nil && rec.Int("n") > 0
	}
	return msgs, maxSeq, hasMore
}

// chatSearchParticipants 返回 @ 候选：最近活跃优先，q 对 nickname/login/owner 子串匹配，
// 先全量过滤再取前 limit，排除自己。
func chatSearchParticipants(q string, limit int, excludeUUID string) []chatMember {
	if limit <= 0 {
		limit = 10
	}
	rows := dbop.Query(gwDB(), `
		SELECT p.uuid, p.nickname, p.auth_login, p.owner, p.auth_agent,
		       COALESCE((SELECT a.data_port FROM agents a WHERE a.name=p.owner), 0) < 0 AS external,
		       COALESCE((SELECT MAX(created) FROM channel_messages g WHERE g.sender=p.uuid), 0) AS last_msg
		FROM participants p
		ORDER BY CASE WHEN last_msg>0 THEN 0 ELSE 1 END, last_msg DESC, p.created DESC`)
	defer rows.Close()
	needle := strings.ToLower(q)
	out := []chatMember{}
	for rows.Next() {
		var uuid, nickname string
		var login, owner, authAgent *string
		var external int
		var lastMsg int64
		act.Assert(rows.Scan(&uuid, &nickname, &login, &owner, &authAgent, &external, &lastMsg))
		if uuid == excludeUUID {
			continue
		}
		if needle != "" {
			hay := nickname
			if login != nil {
				hay += "\x00" + *login
			}
			if owner != nil {
				hay += "\x00" + *owner
			}
			if !strings.Contains(strings.ToLower(hay), needle) {
				continue
			}
		}
		out = append(out, chatMember{UUID: uuid, Nickname: nickname, Login: login, Owner: owner, AuthAgent: authAgent, External: external != 0})
		if len(out) >= limit {
			break
		}
	}
	act.Assert(rows.Err())
	return out
}
