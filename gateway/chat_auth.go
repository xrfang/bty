package gateway

import (
	"net/http"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
)

// chatSessionTTL 是聊天会话的绝对上限：从 Chat.since 起 30 天，超限需重新登录。
const chatSessionTTL = 30 * 86400

// chatIdentity 是已鉴权的聊天主体（人类或 Agent 共用）。
type chatIdentity struct {
	UUID     string // participants.uuid
	Nickname string
	Owner    string // Agent 名；人类为空
	Login    string // auth_login；Agent 为空
	IsAgent  bool
}

// chatAuthErr 是聊天鉴权失败：code + reason + mesg。
// reason 用于前端区分 no_session（跳登录页）与 not_registered（页内取昵称）。
type chatAuthErr struct {
	code   int
	reason string
	mesg   string
}

// reply 把鉴权失败转成 hap 响应（data.reason 供前端分流）。
func (e *chatAuthErr) reply() any {
	return hap.Reply(e.code).WithData(map[string]any{"reason": e.reason}).WithHelp("%s", e.mesg)
}

// loadParticipantByUUID 按 uuid 查参与者；不存在返回 nil。
func loadParticipantByUUID(u string) *chatIdentity {
	rec := dbop.QueryRow(gwDB(),
		`SELECT uuid, nickname, owner, auth_login FROM participants WHERE uuid=?`, u)
	if rec == nil {
		return nil
	}
	owner := rec.Str("owner")
	return &chatIdentity{
		UUID:     rec.Str("uuid"),
		Nickname: rec.Str("nickname"),
		Owner:    owner,
		Login:    rec.Str("auth_login"),
		IsAgent:  owner != "",
	}
}

// chatAgentParticipantUUIDs 返回某 agent 名下全部 participant uuid（wait 未指定 participant 时用）。
func chatAgentParticipantUUIDs(agentName string) []string {
	rows := dbop.Query(gwDB(), `SELECT uuid FROM participants WHERE owner=?`, agentName)
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var u string
		act.Assert(rows.Scan(&u))
		out = append(out, u)
	}
	act.Assert(rows.Err())
	return out
}

// loadAgentParticipant 按 uuid 查参与者并校验其 owner == agentName。
// 不存在或归属不符返回 nil（一个 agent 可拥有多个 participant，不再自动建）。
func loadAgentParticipant(agentName, participantUUID string) *chatIdentity {
	if participantUUID == "" {
		return nil
	}
	p := loadParticipantByUUID(participantUUID)
	if p == nil || p.Owner != agentName {
		return nil
	}
	return p
}

// resolveChatIdentity 解析请求的聊天身份。
// Bearer 优先（无效不回退 cookie）；否则用 gw_device cookie 查 device.identity.Chat。
// participantUUID 仅对 Bearer 分支生效：非空则校验其 owner == agent name 并返回该角色身份，
// 为空则返回最小 Agent 身份（UUID 空，供纯读端点用）。Cookie 分支忽略 participantUUID。
func resolveChatIdentity(r *http.Request, participantUUID string) (*chatIdentity, *chatAuthErr) {
	if r.Header.Get("Authorization") != "" {
		agentName := authAgentByKey(gwDB(), r)
		if agentName == "" {
			return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "invalid_key", mesg: "API Key 无效"}
		}
		if participantUUID == "" {
			// 多角色后不再自动建 participant：仅返回最小 Agent 身份（UUID 为空）。
			return &chatIdentity{Owner: agentName, IsAgent: true}, nil
		}
		p := loadAgentParticipant(agentName, participantUUID)
		if p == nil {
			return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "invalid_participant", mesg: "participant 不存在或不属于该 Agent"}
		}
		return p, nil
	}

	uuid := requestDeviceUUID(r)
	if uuid == "" {
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "no_session", mesg: "聊天会话不存在"}
	}
	identity := loadDeviceIdentity(uuid)
	if identity == nil {
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "no_session", mesg: "聊天会话不存在"}
	}
	if identity.Chat == nil {
		// device 身份有效但没有聊天会话：曾通过 /api/select 登录过某 agent 时，
		// 说明凭据已验证但尚未取昵称，前端据此在页内补登记。
		if len(identity.Logins) > 0 {
			return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "not_registered", mesg: "尚未登记聊天昵称"}
		}
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "no_session", mesg: "聊天会话不存在"}
	}
	if time.Now().Unix()-identity.Chat.Since > chatSessionTTL {
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "no_session", mesg: "聊天会话已过期"}
	}
	p := loadParticipantByUUID(identity.Chat.Participant)
	if p == nil || p.Owner != "" {
		// 参与者不存在，或指向 Agent 记录（防御性拒绝人类会话冒用 Agent 身份）。
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "no_session", mesg: "聊天会话无效"}
	}
	return p, nil
}

// resolveChatWriteIdentity 用于写端点（以某角色行动）：在 resolveChatIdentity 基础上要求
// 身份必须绑定到一个具体 participant。Cookie 人类会话天然有 UUID；Bearer 必须带 participant
// uuid（否则 resolveChatIdentity 返回 UUID 为空的最小身份，此处拒绝）。
func resolveChatWriteIdentity(r *http.Request, participantUUID string) (*chatIdentity, *chatAuthErr) {
	id, ae := resolveChatIdentity(r, participantUUID)
	if ae != nil {
		return nil, ae
	}
	if id.UUID == "" {
		return nil, &chatAuthErr{code: http.StatusUnauthorized, reason: "invalid_participant", mesg: "Bearer 请求必须指定 participant uuid"}
	}
	return id, nil
}

// recordChatLogin 把 (agent, login) 记入 device.identity.Logins 并落盘/下发 cookie，
// 不签发聊天会话。用于聊天室登录"未登记"分支：/api/chat/me 靠 Logins 非空识别
// not_registered（页内取昵称），否则 Logins 为空会返回 no_session 把用户弹回登录页。
func recordChatLogin(w http.ResponseWriter, r *http.Request, agent, login string) {
	gwUUID := requestDeviceUUID(r)
	identity := loadDeviceIdentity(gwUUID)
	if identity == nil {
		identity = &deviceIdentity{}
	}
	if identity.Logins == nil {
		identity.Logins = map[string]string{}
	}
	identity.Logins[agent] = login
	// 未登记分支：清掉可能悬空的旧聊天会话（participant 已被删/换人），
	// 否则 /api/chat/me 会因 Chat 指向不存在的 participant 返回 no_session 弹回登录页。
	identity.Chat = nil
	gwUUID = bindDevice(gwUUID, marshalIdentity(identity))
	setGwDeviceCookie(w, gwUUID)
}

// bindChatSession 把聊天会话写入 device.identity.Chat 并下发 gw_device cookie。
// 同时记录 Logins[agent]=login，保证聊天会话过期/清除后仍能识别 not_registered。
func bindChatSession(w http.ResponseWriter, r *http.Request, participant, agent, login string) {
	gwUUID := requestDeviceUUID(r)
	identity := loadDeviceIdentity(gwUUID)
	if identity == nil {
		identity = &deviceIdentity{}
	}
	if identity.Logins == nil {
		identity.Logins = map[string]string{}
	}
	identity.Logins[agent] = login
	identity.Chat = &chatSession{
		Participant: participant,
		Agent:       agent,
		Login:       login,
		Since:       time.Now().Unix(),
	}
	gwUUID = bindDevice(gwUUID, marshalIdentity(identity))
	setGwDeviceCookie(w, gwUUID)
}
