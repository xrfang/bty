package gateway

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
	"uuid"

	"bty/internal"
	"bty/internal/keyex"
	"bty/internal/ratelimit"

	"go.xrfang.cn/dbop/v2"
)

// chatTestEnv 是聊天室测试环境：独立内存库 + 独立 mux（注册聊天 API）。
type chatTestEnv struct {
	t   *testing.T
	db  *sql.DB
	mux *http.ServeMux
}

// chatTestDDL 与 assets/schema/gateway/*.sql、device.sql 逐字一致。
var chatTestDDL = []string{
	`CREATE TABLE device (
		uuid TEXT PRIMARY KEY,
		identity TEXT NOT NULL,
		issued INTEGER NOT NULL,
		used INTEGER NOT NULL
	)`,
	`CREATE INDEX idx_device_identity ON device(identity)`,
	`CREATE TABLE config (
		key TEXT PRIMARY KEY,
		val TEXT NOT NULL,
		usage TEXT NOT NULL DEFAULT '',
		redacted INTEGER NOT NULL DEFAULT 0,
		is_multi INTEGER NOT NULL DEFAULT 0,
		disabled INTEGER NOT NULL DEFAULT 0
	)`,
	`CREATE TABLE artifacts (
		version TEXT NOT NULL,
		arch TEXT NOT NULL,
		sha256 TEXT NOT NULL,
		blob BLOB NOT NULL,
		created INTEGER NOT NULL,
		UNIQUE(version, arch)
	)`,
	`CREATE TABLE agents (
		name TEXT PRIMARY KEY,
		key_hash TEXT NOT NULL,
		data_port INTEGER,
		version TEXT,
		created INTEGER NOT NULL DEFAULT (unixepoch()),
		updated INTEGER NOT NULL DEFAULT (unixepoch())
	)`,
	`CREATE INDEX idx_agents_key_hash ON agents(key_hash)`,
	`CREATE TABLE participants (
		uuid TEXT PRIMARY KEY,
		owner TEXT,
		auth_agent TEXT,
		auth_login TEXT,
		nickname TEXT NOT NULL,
		created INTEGER NOT NULL DEFAULT (unixepoch())
	)`,
	`CREATE UNIQUE INDEX idx_participants_auth ON participants(auth_agent, auth_login) WHERE auth_agent IS NOT NULL`,
	`CREATE TABLE channels (
		id TEXT PRIMARY KEY,
		name TEXT NOT NULL,
		memo TEXT,
		created INTEGER NOT NULL DEFAULT (unixepoch())
	)`,
	`CREATE TABLE channel_members (
		channel_id TEXT NOT NULL,
		participant_uuid TEXT NOT NULL,
		joined INTEGER NOT NULL DEFAULT (unixepoch()),
		PRIMARY KEY (channel_id, participant_uuid)
	)`,
	`CREATE INDEX idx_channel_members_participant ON channel_members(participant_uuid)`,
	`CREATE TABLE channel_messages (
		channel_id TEXT NOT NULL,
		seq INTEGER NOT NULL,
		uuid TEXT NOT NULL,
		sender TEXT NOT NULL,
		content TEXT NOT NULL,
		created INTEGER NOT NULL DEFAULT (unixepoch()),
		PRIMARY KEY (channel_id, seq)
	)`,
	`CREATE UNIQUE INDEX idx_channel_messages_uuid ON channel_messages(uuid)`,
	`CREATE TABLE message_mentions (
		channel_id TEXT NOT NULL,
		seq INTEGER NOT NULL,
		participant_uuid TEXT NOT NULL,
		PRIMARY KEY (channel_id, seq, participant_uuid)
	)`,
	`CREATE INDEX idx_message_mentions_participant ON message_mentions(participant_uuid)`,
}

// TestChatTestDDLMatchesSchema 保证测试建库 DDL 与真实 gateway schema 不漂移。
func TestChatTestDDLMatchesSchema(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	for _, ddl := range chatTestDDL {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("建表失败: %v\n%s", err, ddl)
		}
	}
	diffs, err := internal.DiffDB(db, "gateway")
	if err != nil {
		t.Fatalf("结构比对失败: %v", err)
	}
	if len(diffs) != 0 {
		t.Fatalf("测试 DDL 与真实 schema 不一致: %+v", diffs)
	}
}

// newChatTestEnv 建独立内存库（含全部聊天表）并注册聊天 API 到独立 mux。
func newChatTestEnv(t *testing.T) *chatTestEnv {
	t.Helper()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("打开内存库失败: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	// 内存库按连接隔离：限制单连接，保证并发请求共享同一份数据。
	db.SetMaxOpenConns(1)
	for _, ddl := range chatTestDDL {
		if _, err := db.Exec(ddl); err != nil {
			t.Fatalf("建表失败: %v\n%s", err, ddl)
		}
	}
	orig := gwDBVar
	gwDBVar = db
	t.Cleanup(func() { gwDBVar = orig })
	// 重置限流器，避免测试间相互影响。
	chatChannelLimiter = ratelimit.New(time.Minute, 10)
	chatMessageLimiter = ratelimit.New(time.Minute, 60)
	mux := http.NewServeMux()
	apiChat(mux)
	return &chatTestEnv{t: t, db: db, mux: mux}
}

// chatResp 是 hap 响应体。
type chatResp struct {
	Code int             `json:"code"`
	Data json.RawMessage `json:"data"`
	Mesg string          `json:"mesg"`
}

// req 发一个请求并解析 hap 响应。
func (e *chatTestEnv) req(method, path string, body any, cookie, bearer string) chatResp {
	e.t.Helper()
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			e.t.Fatalf("序列化 body 失败: %v", err)
		}
		rdr = bytes.NewReader(b)
	}
	r := httptest.NewRequest(method, path, rdr)
	if body != nil {
		r.Header.Set("Content-Type", "application/json")
	}
	if cookie != "" {
		r.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: cookie})
	}
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, r)
	var cr chatResp
	if err := json.Unmarshal(rec.Body.Bytes(), &cr); err != nil {
		e.t.Fatalf("解析响应失败: %v; body=%s", err, rec.Body.String())
	}
	return cr
}

// createHuman 直接插入人参与者，返回 uuid。
func (e *chatTestEnv) createHuman(authAgent, authLogin, nickname string) string {
	e.t.Helper()
	u := uuid.NewV4().String()
	dbop.Exec(e.db, `INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,NULL,?,?,?)`,
		u, authAgent, authLogin, nickname)
	return u
}

// humanCookie 为参与者签发聊天会话，返回 gw_device cookie 值。
func (e *chatTestEnv) humanCookie(participantUUID, agent, login string) string {
	e.t.Helper()
	id := &deviceIdentity{Chat: &chatSession{
		Participant: participantUUID, Agent: agent, Login: login, Since: time.Now().Unix(),
	}}
	return bindDevice("", marshalIdentity(id))
}

// addAgent 插入一个 agent 并返回其 api key（明文）。
func (e *chatTestEnv) addAgent(name, apiKey string) {
	e.t.Helper()
	dbop.Exec(e.db, `INSERT INTO agents (name, key_hash, created, updated) VALUES (?,?,?,?)`,
		name, keyex.HashAPIKey(apiKey), time.Now().Unix(), time.Now().Unix())
}

// createChannel 通过 API 创建频道，返回频道 id。
func (e *chatTestEnv) createChannel(cookie, name, memo string) string {
	e.t.Helper()
	resp := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": name, "memo": memo}, cookie, "")
	if resp.Code != http.StatusOK {
		e.t.Fatalf("创建频道失败: code=%d mesg=%s", resp.Code, resp.Mesg)
	}
	var ch struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(resp.Data, &ch); err != nil {
		e.t.Fatalf("解析频道失败: %v", err)
	}
	return ch.ID
}

// postMessage 通过 API 发送消息，返回 max_seq。
func (e *chatTestEnv) postMessage(cookie, channelID, msgUUID, content string, mentions []string) chatResp {
	e.t.Helper()
	body := map[string]any{"uuid": msgUUID, "content": content}
	if mentions != nil {
		body["mentions"] = mentions
	}
	return e.req(http.MethodPost, "/api/chat/channels/"+channelID+"/messages", body, cookie, "")
}

// newMsgUUID 生成一个 uuidv4 字符串。
func newMsgUUID() string { return uuid.NewV4().String() }

// TestChatSessionIssueAndVerify 验证人类聊天会话签发（写 identity.Chat）与校验。
func TestChatSessionIssueAndVerify(t *testing.T) {
	e := newChatTestEnv(t)
	u := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(u, "agent1", "alice")

	resp := e.req(http.MethodGet, "/api/chat/me", nil, cookie, "")
	if resp.Code != http.StatusOK {
		t.Fatalf("有效会话应返回 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var me struct {
		UUID     string  `json:"uuid"`
		Nickname string  `json:"nickname"`
		IsAgent  bool    `json:"is_agent"`
		Owner    *string `json:"owner"`
		Login    *string `json:"login"`
	}
	if err := json.Unmarshal(resp.Data, &me); err != nil {
		t.Fatalf("解析 me 失败: %v", err)
	}
	if me.UUID != u || me.Nickname != "小林" || me.IsAgent || me.Owner != nil || me.Login == nil || *me.Login != "alice" {
		t.Fatalf("me 字段不符: %+v", me)
	}
}

// TestChatSessionRejected 验证无效/伪造会话被拒绝（401 + reason）。
func TestChatSessionRejected(t *testing.T) {
	e := newChatTestEnv(t)
	u := e.createHuman("agent1", "alice", "小林")

	// 无 cookie
	if r := e.req(http.MethodGet, "/api/chat/me", nil, "", ""); r.Code != 401 {
		t.Fatalf("无 cookie 应 401，实际 %d", r.Code)
	}
	// device 行不存在
	if r := e.req(http.MethodGet, "/api/chat/me", nil, "no-such-device", ""); r.Code != 401 {
		t.Fatalf("device 行不存在应 401，实际 %d", r.Code)
	}
	// Chat 为空（无 Logins）→ no_session
	emptyCookie := bindDevice("", marshalIdentity(&deviceIdentity{}))
	r := e.req(http.MethodGet, "/api/chat/me", nil, emptyCookie, "")
	if r.Code != 401 || !bytes.Contains(r.Data, []byte("no_session")) {
		t.Fatalf("Chat 为空应 401 no_session，实际 code=%d data=%s", r.Code, r.Data)
	}
	// 超 30 天上限
	old := &deviceIdentity{Chat: &chatSession{
		Participant: u, Agent: "agent1", Login: "alice", Since: time.Now().Unix() - chatSessionTTL - 10,
	}}
	oldCookie := bindDevice("", marshalIdentity(old))
	if r := e.req(http.MethodGet, "/api/chat/me", nil, oldCookie, ""); r.Code != 401 {
		t.Fatalf("超 30 天应 401，实际 %d", r.Code)
	}
	// 参与者是 Agent 记录（owner IS NOT NULL）→ 防御性拒绝
	agentUUID := uuid.NewV4().String()
	dbop.Exec(e.db, `INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,?,NULL,NULL,?)`,
		agentUUID, "agentX", "agentX")
	spoof := &deviceIdentity{Chat: &chatSession{Participant: agentUUID, Agent: "agent1", Login: "alice", Since: time.Now().Unix()}}
	spoofCookie := bindDevice("", marshalIdentity(spoof))
	if r := e.req(http.MethodGet, "/api/chat/me", nil, spoofCookie, ""); r.Code != 401 {
		t.Fatalf("人类会话指向 Agent 记录应 401，实际 %d", r.Code)
	}
}

// TestChatSessionNotRegistered 验证 device 身份有效但无 Chat、且已登录过某 agent 时
// 返回 401 not_registered（前端据此在页内取昵称，而非跳登录页）。
func TestChatSessionNotRegistered(t *testing.T) {
	e := newChatTestEnv(t)
	// 有 Logins 但无 Chat：说明凭据已验证、尚未登记参与者。
	id := &deviceIdentity{Logins: map[string]string{"agent1": "alice"}}
	cookie := bindDevice("", marshalIdentity(id))
	r := e.req(http.MethodGet, "/api/chat/me", nil, cookie, "")
	if r.Code != 401 || !bytes.Contains(r.Data, []byte("not_registered")) {
		t.Fatalf("应 401 not_registered，实际 code=%d data=%s", r.Code, r.Data)
	}
}

// TestChatAgentAuthAndAutoRegister 验证 Agent Bearer 鉴权与首次调用自动登记。
func TestChatAgentAuthAndAutoRegister(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "secret-key-A")

	// 首次调用：自动登记参与者（owner=agentA，nickname=agentA）。
	resp := e.req(http.MethodGet, "/api/chat/me", nil, "", "secret-key-A")
	if resp.Code != http.StatusOK {
		t.Fatalf("Agent 首次调用应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var me struct {
		UUID    string  `json:"uuid"`
		Owner   *string `json:"owner"`
		IsAgent bool    `json:"is_agent"`
		Login   *string `json:"login"`
	}
	json.Unmarshal(resp.Data, &me)
	if !me.IsAgent || me.Owner == nil || *me.Owner != "agentA" || me.Login != nil {
		t.Fatalf("Agent 身份字段不符: %+v", me)
	}
	// 再次调用：幂等，同一 uuid。
	resp2 := e.req(http.MethodGet, "/api/chat/me", nil, "", "secret-key-A")
	var me2 struct {
		UUID string `json:"uuid"`
	}
	json.Unmarshal(resp2.Data, &me2)
	if me2.UUID != me.UUID {
		t.Fatalf("重复调用应返回同一参与者: %s vs %s", me.UUID, me2.UUID)
	}
	// 无效 key → 401
	if r := e.req(http.MethodGet, "/api/chat/me", nil, "", "bad-key"); r.Code != 401 {
		t.Fatalf("无效 key 应 401，实际 %d", r.Code)
	}
	// Bearer 优先：同时带有效 cookie 与无效 Bearer → 401，不回退 cookie。
	u := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(u, "agent1", "alice")
	if r := e.req(http.MethodGet, "/api/chat/me", nil, cookie, "bad-key"); r.Code != 401 {
		t.Fatalf("Bearer 无效不应回退 cookie，实际 %d", r.Code)
	}
}

// TestChatAgentWriteRequiresParticipant 验证 Bearer 写端点必须带 participant uuid，
// 且该 uuid 的 owner 必须等于 agent name；带合法 participant 可正常创建频道/发消息/退出。
func TestChatAgentWriteRequiresParticipant(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")
	e.addAgent("agentB", "keyB")

	// 显式创建 agent 角色 participant。
	pr := e.req(http.MethodPost, "/api/chat/participants", map[string]any{"nickname": "角色甲"}, "", "keyA")
	if pr.Code != http.StatusOK {
		t.Fatalf("创建 participant 失败: code=%d mesg=%s", pr.Code, pr.Mesg)
	}
	var p struct {
		UUID string `json:"uuid"`
	}
	json.Unmarshal(pr.Data, &p)
	if p.UUID == "" {
		t.Fatal("创建 participant 未返回 uuid")
	}

	// 不带 participant → 401 invalid_participant。
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "无角色"}, "", "keyA"); r.Code != 401 || !bytes.Contains(r.Data, []byte("invalid_participant")) {
		t.Fatalf("Bearer 写端点缺 participant 应 401 invalid_participant，实际 code=%d data=%s", r.Code, r.Data)
	}
	// 冒用他人 participant → 401 invalid_participant。
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "冒用", "participant": p.UUID}, "", "keyB"); r.Code != 401 || !bytes.Contains(r.Data, []byte("invalid_participant")) {
		t.Fatalf("冒用他人 participant 应 401 invalid_participant，实际 code=%d data=%s", r.Code, r.Data)
	}
	// 带合法 participant → 创建频道成功。
	cr := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "角色频道", "participant": p.UUID}, "", "keyA")
	if cr.Code != http.StatusOK {
		t.Fatalf("带合法 participant 创建频道应 200，实际 code=%d mesg=%s", cr.Code, cr.Mesg)
	}
	var ch struct {
		ID string `json:"id"`
	}
	json.Unmarshal(cr.Data, &ch)
	// 发消息成功。
	mr := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/messages",
		map[string]any{"uuid": newMsgUUID(), "content": "hi", "participant": p.UUID}, "", "keyA")
	if mr.Code != http.StatusOK {
		t.Fatalf("带合法 participant 发消息应 200，实际 code=%d mesg=%s", mr.Code, mr.Mesg)
	}
	// 退出频道成功。
	lr := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/leave",
		map[string]any{"participant": p.UUID}, "", "keyA")
	if lr.Code != http.StatusOK {
		t.Fatalf("带合法 participant 退出频道应 200，实际 code=%d mesg=%s", lr.Code, lr.Mesg)
	}
}

// TestChatLoginRegisterIssueSession 验证 /api/chat/login 与 /api/chat/register 写 Chat + cookie。
func TestChatLoginRegisterIssueSession(t *testing.T) {
	e := newChatTestEnv(t)
	// 直接测 bindChatSession 的语义：登记后写 Chat。
	u := e.createHuman("agent1", "bob", "阿波")
	rec := httptest.NewRecorder()
	r := httptest.NewRequest(http.MethodPost, "/api/chat/login", nil)
	bindChatSession(rec, r, u, "agent1", "bob")
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != gwDeviceCookieName {
		t.Fatalf("应下发 gw_device cookie，实际 %+v", cookies)
	}
	id := loadDeviceIdentity(cookies[0].Value)
	if id == nil || id.Chat == nil || id.Chat.Participant != u || id.Chat.Agent != "agent1" || id.Chat.Login != "bob" {
		t.Fatalf("identity.Chat 未正确写入: %+v", id)
	}
}

// TestChatCreateChannelAutoMember 验证创建频道并自动成为成员。
func TestChatCreateChannelAutoMember(t *testing.T) {
	e := newChatTestEnv(t)
	u := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(u, "agent1", "alice")

	chID := e.createChannel(cookie, "产品讨论", "讨论产品")
	// 成员列表应含创建者。
	resp := e.req(http.MethodGet, "/api/chat/channels/"+chID+"/members", nil, cookie, "")
	if resp.Code != 200 {
		t.Fatalf("成员列表应 200，实际 %d", resp.Code)
	}
	var ml struct {
		Members []chatMember `json:"members"`
	}
	json.Unmarshal(resp.Data, &ml)
	if len(ml.Members) != 1 || ml.Members[0].UUID != u {
		t.Fatalf("创建者应自动成为成员: %+v", ml.Members)
	}
	// 空名/超长名应 400。
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "   "}, cookie, ""); r.Code != 400 {
		t.Fatalf("空名应 400，实际 %d", r.Code)
	}
	long := ""
	for range 33 {
		long += "字"
	}
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": long}, cookie, ""); r.Code != 400 {
		t.Fatalf("超长名应 400，实际 %d", r.Code)
	}
}

// TestChatCreateChannelInvite 验证创建频道时 invite 静默加成员、去重、不存在的 uuid 返回 400。
func TestChatCreateChannelInvite(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")

	// 注册 bob 的 waiter，验证邀请不触发 wait 通知。
	waiter := chatDispatch.register([]string{bob})
	defer chatDispatch.unregister(waiter)

	resp := e.req(http.MethodPost, "/api/chat/channels", map[string]any{
		"name":   "邀请频道",
		"invite": []string{bob, bob, "  "},
	}, aliceCookie, "")
	if resp.Code != 200 {
		t.Fatalf("带 invite 创建频道应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var ch struct {
		ID          string `json:"id"`
		MemberCount int64  `json:"member_count"`
	}
	json.Unmarshal(resp.Data, &ch)
	if ch.MemberCount != 2 {
		t.Fatalf("成员数应为 2（创建者 + bob），实际 %d", ch.MemberCount)
	}
	if !chatChannelMemberSet(ch.ID)[bob] {
		t.Fatal("被邀请者应成为成员")
	}
	select {
	case ev := <-waiter.ch:
		t.Fatalf("邀请不应触发 wait 通知，实际收到 %+v", ev)
	default:
	}

	// 不存在的 uuid 应 400。
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{
		"name":   "坏邀请",
		"invite": []string{uuid.NewV4().String()},
	}, aliceCookie, ""); r.Code != 400 {
		t.Fatalf("邀请不存在的 uuid 应 400，实际 %d", r.Code)
	}
}

// TestChatNoACL 验证无 ACL：非成员可读可写任意频道。
func TestChatNoACL(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	bobCookie := e.humanCookie(bob, "agent1", "bob")

	chID := e.createChannel(aliceCookie, "技术交流", "")
	// bob 不是成员，但可以发言。
	resp := e.postMessage(bobCookie, chID, newMsgUUID(), "非成员发言", nil)
	if resp.Code != 200 {
		t.Fatalf("非成员发言应成功，实际 %d: %s", resp.Code, resp.Mesg)
	}
	// bob 发言后自动成为成员。
	if !chatChannelMemberSet(chID)[bob] {
		t.Fatal("发言后应自动成为成员")
	}
	// 第三个非成员可读消息。
	carol := e.createHuman("agent1", "carol", "小卡")
	carolCookie := e.humanCookie(carol, "agent1", "carol")
	if r := e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages", nil, carolCookie, ""); r.Code != 200 {
		t.Fatalf("非成员读消息应成功，实际 %d", r.Code)
	}
}

// TestChatMentionAutoMember 验证被 @ 自动成为成员，且提及目标必须存在。
func TestChatMentionAutoMember(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")

	chID := e.createChannel(aliceCookie, "闲聊", "")
	resp := e.postMessage(aliceCookie, chID, newMsgUUID(), "你好 @阿波", []string{bob})
	if resp.Code != 200 {
		t.Fatalf("带提及发言应成功，实际 %d: %s", resp.Code, resp.Mesg)
	}
	if !chatChannelMemberSet(chID)[bob] {
		t.Fatal("被 @ 应自动成为成员")
	}
	// 提及不存在的参与者 → 400。
	if r := e.postMessage(aliceCookie, chID, newMsgUUID(), "x", []string{"no-such-uuid"}); r.Code != 400 {
		t.Fatalf("提及不存在参与者应 400，实际 %d", r.Code)
	}
}

// TestChatSeqUniqueConcurrent 验证并发发言 seq 唯一且递增。
func TestChatSeqUniqueConcurrent(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(cookie, "并发", "")

	const n = 20
	done := make(chan struct{}, n)
	for range n {
		go func() {
			defer func() { done <- struct{}{} }()
			e.postMessage(cookie, chID, newMsgUUID(), "并发消息", nil)
		}()
	}
	for range n {
		<-done
	}
	// 校验 seq 为 1..n 且无重复。
	rows := dbop.Query(e.db, `SELECT seq FROM channel_messages WHERE channel_id=? ORDER BY seq`, chID)
	defer rows.Close()
	var seqs []int64
	for rows.Next() {
		var s int64
		rows.Scan(&s)
		seqs = append(seqs, s)
	}
	if len(seqs) != n {
		t.Fatalf("应有 %d 条消息，实际 %d", n, len(seqs))
	}
	for i, s := range seqs {
		if s != int64(i+1) {
			t.Fatalf("seq 应为 1..%d 递增，实际 %v", n, seqs)
		}
	}
}

// TestChatUUIDIdempotent 验证客户端 uuid 幂等（含跨频道碰撞）。
func TestChatUUIDIdempotent(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")
	ch1 := e.createChannel(cookie, "频道一", "")
	ch2 := e.createChannel(cookie, "频道二", "")

	msgUUID := newMsgUUID()
	r1 := e.postMessage(cookie, ch1, msgUUID, "第一条", nil)
	if r1.Code != 200 {
		t.Fatalf("首次发送应成功: %d", r1.Code)
	}
	var m1 struct {
		MaxSeq int64 `json:"max_seq"`
	}
	json.Unmarshal(r1.Data, &m1)
	if m1.MaxSeq != 1 {
		t.Fatalf("首次发送 max_seq 应为 1，实际 %d", m1.MaxSeq)
	}
	// 重复提交：不新增行、不分配新 seq、返回相同 max_seq。
	r2 := e.postMessage(cookie, ch1, msgUUID, "第一条", nil)
	var m2 struct {
		MaxSeq int64 `json:"max_seq"`
	}
	json.Unmarshal(r2.Data, &m2)
	if m2.MaxSeq != 1 {
		t.Fatalf("重复提交 max_seq 应仍为 1，实际 %d", m2.MaxSeq)
	}
	var cnt int
	e.db.QueryRow(`SELECT COUNT(*) FROM channel_messages WHERE channel_id=?`, ch1).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("重复提交不应新增行，实际 %d 行", cnt)
	}
	// 同一 uuid 发到另一频道：不插入，返回目标频道当前 max_seq（0）。
	r3 := e.postMessage(cookie, ch2, msgUUID, "跨频道", nil)
	var m3 struct {
		MaxSeq int64 `json:"max_seq"`
	}
	json.Unmarshal(r3.Data, &m3)
	if r3.Code != 200 || m3.MaxSeq != 0 {
		t.Fatalf("跨频道碰撞应返回目标频道 max_seq=0，实际 code=%d max_seq=%d", r3.Code, m3.MaxSeq)
	}
	e.db.QueryRow(`SELECT COUNT(*) FROM channel_messages WHERE channel_id=?`, ch2).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("跨频道碰撞不应插入，实际 %d 行", cnt)
	}
	// uuid 缺失/非法 → 400。
	if r := e.postMessage(cookie, ch1, "not-a-uuid", "x", nil); r.Code != 400 {
		t.Fatalf("非法 uuid 应 400，实际 %d", r.Code)
	}
}

// TestChatMessageMentionAtomic 验证消息与提及关系原子写入。
func TestChatMessageMentionAtomic(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	cookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(cookie, "原子", "")

	e.postMessage(cookie, chID, newMsgUUID(), "hi", []string{bob})
	var seq int64
	e.db.QueryRow(`SELECT seq FROM channel_messages WHERE channel_id=?`, chID).Scan(&seq)
	var cnt int
	e.db.QueryRow(`SELECT COUNT(*) FROM message_mentions WHERE channel_id=? AND seq=? AND participant_uuid=?`, chID, seq, bob).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("提及关系应写入，实际 %d", cnt)
	}
	// 重复 @ 同一人：主键去重只留一行。
	e.postMessage(cookie, chID, newMsgUUID(), "hi2", []string{bob, bob})
	e.db.QueryRow(`SELECT COUNT(*) FROM message_mentions WHERE channel_id=? AND seq=? AND participant_uuid=?`, chID, seq+1, bob).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("重复 @ 应去重为 1 行，实际 %d", cnt)
	}
}

// TestChatChannelListOrder 验证频道列表按 last_time 倒序，返回 max_seq/last_time/member_count。
func TestChatChannelListOrder(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")

	ch1 := e.createChannel(cookie, "旧频道", "")
	ch2 := e.createChannel(cookie, "新频道", "")
	// 给 ch1 发消息，使其 last_time 更新（晚于 ch2 的 created）。
	time.Sleep(1100 * time.Millisecond)
	e.postMessage(cookie, ch1, newMsgUUID(), "让旧频道活跃", nil)

	resp := e.req(http.MethodGet, "/api/chat/channels", nil, cookie, "")
	if resp.Code != 200 {
		t.Fatalf("频道列表应 200，实际 %d", resp.Code)
	}
	var cl struct {
		Channels []chatChannel `json:"channels"`
	}
	json.Unmarshal(resp.Data, &cl)
	if len(cl.Channels) != 2 {
		t.Fatalf("应有 2 个频道，实际 %d", len(cl.Channels))
	}
	if cl.Channels[0].ID != ch1 {
		t.Fatalf("有消息的频道应排最前，实际顺序: %+v", cl.Channels)
	}
	first := cl.Channels[0]
	if first.MaxSeq != 1 || first.MemberCount != 1 || first.LastTime <= first.Created {
		t.Fatalf("频道字段不符: %+v", first)
	}
	// 空频道 last_time 用 created。
	if cl.Channels[1].ID != ch2 || cl.Channels[1].MaxSeq != 0 || cl.Channels[1].LastTime != cl.Channels[1].Created {
		t.Fatalf("空频道字段不符: %+v", cl.Channels[1])
	}
}

// TestChatChannelListVisibility 验证频道列表只返回我加入的频道：非成员看不到，被 invite 后可见。
func TestChatChannelListVisibility(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	bobCookie := e.humanCookie(bob, "agent1", "bob")

	// alice 建频道，未邀请 bob。
	ch1 := e.createChannel(aliceCookie, "私密频道", "")
	// bob 不是成员，列表应为空。
	listChannels := func(cookie string) []chatChannel {
		resp := e.req(http.MethodGet, "/api/chat/channels", nil, cookie, "")
		if resp.Code != 200 {
			t.Fatalf("频道列表应 200，实际 %d: %s", resp.Code, resp.Mesg)
		}
		var cl struct {
			Channels []chatChannel `json:"channels"`
		}
		json.Unmarshal(resp.Data, &cl)
		return cl.Channels
	}
	if got := listChannels(bobCookie); len(got) != 0 {
		t.Fatalf("非成员不应看到频道，实际 %+v", got)
	}
	if got := listChannels(aliceCookie); len(got) != 1 || got[0].ID != ch1 {
		t.Fatalf("创建者应看到自己的频道，实际 %+v", got)
	}

	// alice 再建一个频道并 invite bob。
	resp := e.req(http.MethodPost, "/api/chat/channels", map[string]any{
		"name":   "邀请可见",
		"invite": []string{bob},
	}, aliceCookie, "")
	if resp.Code != 200 {
		t.Fatalf("带 invite 创建频道应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var ch2 struct {
		ID string `json:"id"`
	}
	json.Unmarshal(resp.Data, &ch2)

	// bob 现在只看到被邀请的那个频道。
	got := listChannels(bobCookie)
	if len(got) != 1 || got[0].ID != ch2.ID {
		t.Fatalf("被邀请后应只看到邀请频道 %s，实际 %+v", ch2.ID, got)
	}
	// alice 看到两个频道。
	if got := listChannels(aliceCookie); len(got) != 2 {
		t.Fatalf("创建者应看到 2 个频道，实际 %d", len(got))
	}
}

// TestChatMessagePagination 验证消息分页：默认最新 50、before/after、limit 上限、has_more、空频道。
func TestChatMessagePagination(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(cookie, "分页", "")

	// 空频道。
	resp := e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages", nil, cookie, "")
	var page struct {
		Messages []chatMessage `json:"messages"`
		MaxSeq   int64         `json:"max_seq"`
		HasMore  bool          `json:"has_more"`
	}
	json.Unmarshal(resp.Data, &page)
	if len(page.Messages) != 0 || page.MaxSeq != 0 || page.HasMore {
		t.Fatalf("空频道应返回空列表: %+v", page)
	}

	// 发 60 条消息。
	for i := range 60 {
		e.postMessage(cookie, chID, newMsgUUID(), "msg", nil)
		_ = i
	}
	// 默认取最新 50 条（seq 11..60），has_more=true。
	resp = e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages", nil, cookie, "")
	json.Unmarshal(resp.Data, &page)
	if len(page.Messages) != 50 || page.MaxSeq != 60 || !page.HasMore {
		t.Fatalf("默认应取最新 50 条且 has_more: len=%d max_seq=%d has_more=%v", len(page.Messages), page.MaxSeq, page.HasMore)
	}
	if page.Messages[0].Seq != 11 || page.Messages[49].Seq != 60 {
		t.Fatalf("默认分页 seq 应为 11..60，实际 %d..%d", page.Messages[0].Seq, page.Messages[49].Seq)
	}
	// before=11 取 seq<11 的最新 50 条（1..10），has_more=false。
	resp = e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages?before=11", nil, cookie, "")
	json.Unmarshal(resp.Data, &page)
	if len(page.Messages) != 10 || page.Messages[0].Seq != 1 || page.Messages[9].Seq != 10 || page.HasMore {
		t.Fatalf("before=11 应返回 1..10 且 has_more=false: len=%d has_more=%v", len(page.Messages), page.HasMore)
	}
	// after=55 增量取 seq>55（56..60），has_more=false。
	resp = e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages?after=55", nil, cookie, "")
	json.Unmarshal(resp.Data, &page)
	if len(page.Messages) != 5 || page.Messages[0].Seq != 56 || page.Messages[4].Seq != 60 || page.HasMore {
		t.Fatalf("after=55 应返回 56..60: len=%d has_more=%v", len(page.Messages), page.HasMore)
	}
	// limit 上限 200：limit=999 被截断，仍返回全部 60 条。
	resp = e.req(http.MethodGet, "/api/chat/channels/"+chID+"/messages?limit=999", nil, cookie, "")
	json.Unmarshal(resp.Data, &page)
	if len(page.Messages) != 60 {
		t.Fatalf("limit 上限应允许返回全部 60 条，实际 %d", len(page.Messages))
	}
	// 消息内嵌发送者展示信息。
	if page.Messages[0].SenderNickname != "小林" || page.Messages[0].SenderIsAgent {
		t.Fatalf("消息应内嵌发送者展示信息: %+v", page.Messages[0])
	}
}

// TestChatLeave 验证退出频道：移除成员关系、频道与历史保留、可再次被 @ 加入、退出未加入幂等。
func TestChatLeave(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	bobCookie := e.humanCookie(bob, "agent1", "bob")
	chID := e.createChannel(aliceCookie, "退出", "")
	e.postMessage(aliceCookie, chID, newMsgUUID(), "历史消息", []string{bob})

	// bob 退出。
	if r := e.req(http.MethodPost, "/api/chat/channels/"+chID+"/leave", nil, bobCookie, ""); r.Code != 200 {
		t.Fatalf("退出应成功，实际 %d", r.Code)
	}
	if chatChannelMemberSet(chID)[bob] {
		t.Fatal("退出后成员关系应移除")
	}
	// 频道与历史消息保留。
	if !chatChannelExists(chID) {
		t.Fatal("频道应保留")
	}
	if chatMaxSeq(chID) != 1 {
		t.Fatalf("历史消息应保留，max_seq 应为 1，实际 %d", chatMaxSeq(chID))
	}
	// 退出未加入过的频道：幂等成功。
	if r := e.req(http.MethodPost, "/api/chat/channels/"+chID+"/leave", nil, bobCookie, ""); r.Code != 200 {
		t.Fatalf("重复退出应幂等成功，实际 %d", r.Code)
	}
	// 再次被 @ 重新加入。
	e.postMessage(aliceCookie, chID, newMsgUUID(), "再 @ 一次", []string{bob})
	if !chatChannelMemberSet(chID)[bob] {
		t.Fatal("再次被 @ 应重新成为成员")
	}
}

// TestChatCleanup30Days 验证 30 天整频道清理（含 members/messages/mentions）且不重新编号。
func TestChatCleanup30Days(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	cookie := e.humanCookie(alice, "agent1", "alice")

	oldCh := e.createChannel(cookie, "旧频道", "")
	e.postMessage(cookie, oldCh, newMsgUUID(), "旧消息", []string{bob})
	newCh := e.createChannel(cookie, "新频道", "")
	e.postMessage(cookie, newCh, newMsgUUID(), "新消息", nil)

	// 把旧频道的消息时间改到 31 天前。
	old := time.Now().Unix() - 31*86400
	dbop.Exec(e.db, `UPDATE channel_messages SET created=? WHERE channel_id=?`, old, oldCh)

	n := chatCleanupExpired(time.Now().Unix())
	if n != 1 {
		t.Fatalf("应清理 1 个频道，实际 %d", n)
	}
	if chatChannelExists(oldCh) {
		t.Fatal("旧频道应被整删")
	}
	for _, tbl := range []string{"channel_members", "channel_messages", "message_mentions"} {
		var cnt int
		e.db.QueryRow(`SELECT COUNT(*) FROM `+tbl+` WHERE channel_id=?`, oldCh).Scan(&cnt)
		if cnt != 0 {
			t.Fatalf("%s 中旧频道行应被删除，实际 %d", tbl, cnt)
		}
	}
	// 新频道保留，且 seq 未重新编号。
	if !chatChannelExists(newCh) || chatMaxSeq(newCh) != 1 {
		t.Fatalf("新频道应保留且 seq 不变: exists=%v max_seq=%d", chatChannelExists(newCh), chatMaxSeq(newCh))
	}
}

// TestChatParticipantsSearch 验证 @ 候选：最近活跃排序、q 过滤后取前 10、排除自己、不排除成员。
func TestChatParticipantsSearch(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	carol := e.createHuman("agent1", "carol", "小卡")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(aliceCookie, "候选", "")

	// bob 发言（最近活跃），carol 从未发言。
	e.postMessage(aliceCookie, chID, newMsgUUID(), "hi", []string{bob})

	resp := e.req(http.MethodGet, "/api/chat/participants?limit=10", nil, aliceCookie, "")
	var pl struct {
		Participants []chatMember `json:"participants"`
	}
	json.Unmarshal(resp.Data, &pl)
	// 排除自己（alice），bob 最近活跃排最前，carol 兜底其后。
	if len(pl.Participants) != 2 {
		t.Fatalf("应返回 2 个候选（排除自己），实际 %d: %+v", len(pl.Participants), pl.Participants)
	}
	if pl.Participants[0].UUID != bob || pl.Participants[1].UUID != carol {
		t.Fatalf("应按最近活跃排序（bob 在前），实际 %+v", pl.Participants)
	}
	// 不排除已在频道内的成员：bob 是成员仍在候选中。
	// q 过滤（子串、大小写不敏感）：q=BOB 命中 bob 的 login。
	resp = e.req(http.MethodGet, "/api/chat/participants?q=BOB", nil, aliceCookie, "")
	json.Unmarshal(resp.Data, &pl)
	if len(pl.Participants) != 1 || pl.Participants[0].UUID != bob {
		t.Fatalf("q=BOB 应命中 bob，实际 %+v", pl.Participants)
	}
	// 先全量过滤再取前 10：构造 12 个候选，q 命中靠后的一个。
	for i := range 12 {
		e.createHuman("agent1", "user"+string(rune('a'+i)), "zzz"+string(rune('a'+i)))
	}
	resp = e.req(http.MethodGet, "/api/chat/participants?q=zzzd&limit=10", nil, aliceCookie, "")
	json.Unmarshal(resp.Data, &pl)
	if len(pl.Participants) != 1 || pl.Participants[0].Nickname != "zzzd" {
		t.Fatalf("应先过滤再取前 10，实际 %+v", pl.Participants)
	}
}

// TestChatDispatcherOnlyNotifiesMembers 验证分发器只通知 channel_members 中的在线等待者。
func TestChatDispatcherOnlyNotifiesMembers(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(aliceCookie, "分发", "") // alice 是成员，bob 不是

	wAlice := chatDispatch.register([]string{alice})
	defer chatDispatch.unregister(wAlice)
	wBob := chatDispatch.register([]string{bob})
	defer chatDispatch.unregister(wBob)

	chatDispatch.notify(chID, 7)
	select {
	case ev := <-wAlice.ch:
		if ev.Channel != chID || ev.MaxID != 7 {
			t.Fatalf("事件载荷不符: %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("成员 alice 应收到通知")
	}
	select {
	case <-wBob.ch:
		t.Fatal("非成员 bob 不应收到通知")
	default:
	}
	// 离线（无等待者）不报错。
	chatDispatch.unregister(wAlice)
	chatDispatch.unregister(wBob)
	chatDispatch.notify(chID, 8)
}

// TestChatWaitReceivesEvent 验证长轮询：新消息落库后立即返回 {channel, max_id}。
func TestChatWaitReceivesEvent(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	bob := e.createHuman("agent1", "bob", "阿波")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	bobCookie := e.humanCookie(bob, "agent1", "bob")
	chID := e.createChannel(aliceCookie, "等待", "")
	e.postMessage(bobCookie, chID, newMsgUUID(), "join", nil) // bob 成为成员

	done := make(chan []byte, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/api/chat/wait?timeout=5", nil)
		r.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: bobCookie})
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, r)
		done <- rec.Body.Bytes()
	}()
	// 等 waiter 注册。
	for range 200 {
		chatDispatch.mu.Lock()
		n := len(chatDispatch.waiters)
		chatDispatch.mu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	e.postMessage(aliceCookie, chID, newMsgUUID(), "新消息", nil)

	select {
	case body := <-done:
		var cr struct {
			Code int `json:"code"`
			Data struct {
				Channels []chatEvent `json:"channels"`
			} `json:"data"`
		}
		json.Unmarshal(body, &cr)
		if cr.Code != 200 || len(cr.Data.Channels) != 1 {
			t.Fatalf("wait 应返回 1 个事件: %s", body)
		}
		ev := cr.Data.Channels[0]
		if ev.Channel != chID || ev.MaxID != 2 {
			t.Fatalf("事件载荷不符: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait 应在收到通知后立即返回")
	}
}

// TestChatWaitTimeoutAndAuth 验证 wait 超时返回空列表、timeout 截断、401 同语义。
func TestChatWaitTimeoutAndAuth(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")

	// timeout=1 超时 → 200 + channels:[]。
	start := time.Now()
	resp := e.req(http.MethodGet, "/api/chat/wait?timeout=1", nil, cookie, "")
	if resp.Code != 200 {
		t.Fatalf("超时应 200，实际 %d", resp.Code)
	}
	var w struct {
		Channels []chatEvent `json:"channels"`
	}
	json.Unmarshal(resp.Data, &w)
	if len(w.Channels) != 0 {
		t.Fatalf("超时应返回空列表，实际 %+v", w.Channels)
	}
	if time.Since(start) < 900*time.Millisecond {
		t.Fatalf("应等待约 1 秒，实际 %v", time.Since(start))
	}
	// 401 与其他端点同语义（no_session）。
	r := e.req(http.MethodGet, "/api/chat/wait?timeout=1", nil, "", "")
	if r.Code != 401 || !bytes.Contains(r.Data, []byte("no_session")) {
		t.Fatalf("wait 无会话应 401 no_session，实际 code=%d data=%s", r.Code, r.Data)
	}
	// timeout 截断到上限 30 秒。
	if d := chatWaitTimeout(999); d != 30*time.Second {
		t.Fatalf("timeout 应截断到 30s，实际 %v", d)
	}
	if d := chatWaitTimeout(0); d != 30*time.Second {
		t.Fatalf("timeout 缺省应为 30s，实际 %v", d)
	}
	if d := chatWaitTimeout(5); d != 5*time.Second {
		t.Fatalf("timeout=5 应为 5s，实际 %v", d)
	}
}

// TestChatRateLimit 验证创建频道 / 发言超限返回 429。
func TestChatRateLimit(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")

	// 创建频道 10 次/分钟：第 11 次 429。
	for i := range 10 {
		if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "c"}, cookie, ""); r.Code != 200 {
			t.Fatalf("第 %d 次创建应成功，实际 %d", i+1, r.Code)
		}
	}
	if r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "c"}, cookie, ""); r.Code != 429 {
		t.Fatalf("第 11 次创建应 429，实际 %d", r.Code)
	}

	// 发言 60 次/分钟：第 61 次 429。
	chatChannelLimiter = ratelimit.New(time.Minute, 10) // 重置创建限流，避免影响建频道
	chID := e.createChannel(cookie, "限流", "")
	for i := range 60 {
		if r := e.postMessage(cookie, chID, newMsgUUID(), "m", nil); r.Code != 200 {
			t.Fatalf("第 %d 次发言应成功，实际 %d", i+1, r.Code)
		}
	}
	if r := e.postMessage(cookie, chID, newMsgUUID(), "m", nil); r.Code != 429 {
		t.Fatalf("第 61 次发言应 429，实际 %d", r.Code)
	}
}

// TestChatUUIDIdempotentNoDispatch 验证幂等命中（重复 uuid）不触发分发。
func TestChatUUIDIdempotentNoDispatch(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	cookie := e.humanCookie(alice, "agent1", "alice")
	chID := e.createChannel(cookie, "幂等分发", "")

	w := chatDispatch.register([]string{alice})
	defer chatDispatch.unregister(w)

	msgUUID := newMsgUUID()
	e.postMessage(cookie, chID, msgUUID, "首次", nil)
	select {
	case <-w.ch:
	case <-time.After(time.Second):
		t.Fatal("首次发送应触发分发")
	}
	// 重复提交同一 uuid：不插入、不分配新 seq、不触发分发。
	e.postMessage(cookie, chID, msgUUID, "首次", nil)
	select {
	case ev := <-w.ch:
		t.Fatalf("幂等命中不应触发分发，却收到 %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// waitWaiter 等待分发器出现至少 n 个等待者（长轮询注册是异步的）。
func waitWaiter(t *testing.T, n int) {
	t.Helper()
	for range 200 {
		chatDispatch.mu.Lock()
		got := len(chatDispatch.waiters)
		chatDispatch.mu.Unlock()
		if got >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("等待 %d 个 waiter 注册超时", n)
}

// TestChatWaitMultiParticipant 验证 wait 支持多 participant（逗号分隔 / Bearer 省略取名下全部），
// 事件带 participant 字段，且 dispatcher 按 participant 集合匹配等待者。
func TestChatWaitMultiParticipant(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")
	e.addAgent("agentB", "keyB")

	createP := func(nick string) string {
		r := e.req(http.MethodPost, "/api/chat/participants", map[string]any{"nickname": nick}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建 participant 失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var p struct {
			UUID string `json:"uuid"`
		}
		json.Unmarshal(r.Data, &p)
		return p.UUID
	}
	p1 := createP("角色一")
	p2 := createP("角色二")

	// p1 建频道（自动成为成员），p2 发言加入频道。
	cr := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": "多角色", "participant": p1}, "", "keyA")
	if cr.Code != 200 {
		t.Fatalf("创建频道失败: code=%d mesg=%s", cr.Code, cr.Mesg)
	}
	var ch struct {
		ID string `json:"id"`
	}
	json.Unmarshal(cr.Data, &ch)
	if r := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/messages",
		map[string]any{"uuid": newMsgUUID(), "content": "join", "participant": p2}, "", "keyA"); r.Code != 200 {
		t.Fatalf("p2 发言失败: code=%d mesg=%s", r.Code, r.Mesg)
	}

	// 逗号分隔两个 participant：命中其中一个即收到带 participant 的事件。
	done := make(chan []byte, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/api/chat/wait?timeout=5&participant="+p1+","+p2, nil)
		r.Header.Set("Authorization", "Bearer keyA")
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, r)
		done <- rec.Body.Bytes()
	}()
	waitWaiter(t, 1)
	if r := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/messages",
		map[string]any{"uuid": newMsgUUID(), "content": "触发", "participant": p1}, "", "keyA"); r.Code != 200 {
		t.Fatalf("触发发言失败: code=%d mesg=%s", r.Code, r.Mesg)
	}
	select {
	case body := <-done:
		var cr struct {
			Code int `json:"code"`
			Data struct {
				Channels []chatEvent `json:"channels"`
			} `json:"data"`
		}
		json.Unmarshal(body, &cr)
		if cr.Code != 200 || len(cr.Data.Channels) != 1 {
			t.Fatalf("wait 应返回 1 个事件: %s", body)
		}
		ev := cr.Data.Channels[0]
		if ev.Channel != ch.ID || (ev.Participant != p1 && ev.Participant != p2) {
			t.Fatalf("事件载荷不符: %+v", ev)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait 应在收到通知后立即返回")
	}

	// Bearer 省略 participant：等待该 agent 名下全部 participant。
	done2 := make(chan []byte, 1)
	go func() {
		r := httptest.NewRequest(http.MethodGet, "/api/chat/wait?timeout=5", nil)
		r.Header.Set("Authorization", "Bearer keyA")
		rec := httptest.NewRecorder()
		e.mux.ServeHTTP(rec, r)
		done2 <- rec.Body.Bytes()
	}()
	waitWaiter(t, 1)
	if r := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/messages",
		map[string]any{"uuid": newMsgUUID(), "content": "触发2", "participant": p2}, "", "keyA"); r.Code != 200 {
		t.Fatalf("触发发言失败: code=%d mesg=%s", r.Code, r.Mesg)
	}
	select {
	case body := <-done2:
		var cr struct {
			Code int `json:"code"`
			Data struct {
				Channels []chatEvent `json:"channels"`
			} `json:"data"`
		}
		json.Unmarshal(body, &cr)
		if cr.Code != 200 || len(cr.Data.Channels) != 1 {
			t.Fatalf("wait 应返回 1 个事件: %s", body)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("wait 应在收到通知后立即返回")
	}

	// 冒用他人 participant → 401 invalid_participant。
	if r := e.req(http.MethodGet, "/api/chat/wait?timeout=1&participant="+p1, nil, "", "keyB"); r.Code != 401 || !bytes.Contains(r.Data, []byte("invalid_participant")) {
		t.Fatalf("冒用他人 participant 应 401 invalid_participant，实际 code=%d data=%s", r.Code, r.Data)
	}
}

// TestChatAgentMultipleParticipants 验证一个 agent 可显式创建多个 participant（uuid 不同），
// 且每个 participant 都能通过 Bearer + participant uuid 定位到自己的身份。
func TestChatAgentMultipleParticipants(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")

	createP := func(nick string) string {
		r := e.req(http.MethodPost, "/api/chat/participants", map[string]any{"nickname": nick}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建 participant 失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var p struct {
			UUID string `json:"uuid"`
		}
		json.Unmarshal(r.Data, &p)
		return p.UUID
	}
	p1 := createP("角色一")
	p2 := createP("角色二")
	if p1 == "" || p2 == "" || p1 == p2 {
		t.Fatalf("同一 agent 应可创建多个 participant 且 uuid 不同: p1=%q p2=%q", p1, p2)
	}
	// 两个 participant 的 owner 都是 agentA。
	var n int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM participants WHERE owner='agentA' AND uuid IN (?,?)`, p1, p2).Scan(&n); err != nil {
		t.Fatalf("查询 participants 失败: %v", err)
	}
	if n != 2 {
		t.Fatalf("两个 participant 应都属于 agentA，实际命中 %d", n)
	}
	// GET /api/chat/me?participant= 分别返回对应身份。
	for _, p := range []string{p1, p2} {
		r := e.req(http.MethodGet, "/api/chat/me?participant="+p, nil, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("me?participant=%s 应 200，实际 code=%d mesg=%s", p, r.Code, r.Mesg)
		}
		var me struct {
			UUID  string `json:"uuid"`
			Owner string `json:"owner"`
		}
		json.Unmarshal(r.Data, &me)
		if me.UUID != p || me.Owner != "agentA" {
			t.Fatalf("me 身份不符: %+v", me)
		}
	}
}

// TestChatDispatcherMatchesParticipantSet 验证 dispatcher 按 waiter 的 participant 集合匹配：
// 只有 waiter 集合中且是频道成员的 participant 才会收到事件，事件带对应 participant。
func TestChatDispatcherMatchesParticipantSet(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")

	createP := func(nick string) string {
		r := e.req(http.MethodPost, "/api/chat/participants", map[string]any{"nickname": nick}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建 participant 失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var p struct {
			UUID string `json:"uuid"`
		}
		json.Unmarshal(r.Data, &p)
		return p.UUID
	}
	p1 := createP("角色一")
	p2 := createP("角色二")
	p3 := createP("角色三")

	// ch1 只有 p1 是成员；ch2 只有 p2 是成员。
	createCh := func(p, name string) string {
		r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": name, "participant": p}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建频道失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var ch struct {
			ID string `json:"id"`
		}
		json.Unmarshal(r.Data, &ch)
		return ch.ID
	}
	ch1 := createCh(p1, "频道一")
	ch2 := createCh(p2, "频道二")

	w := chatDispatch.register([]string{p1, p2})
	defer chatDispatch.unregister(w)

	// ch1 通知 → 只命中 p1。
	chatDispatch.notify(ch1, 3)
	select {
	case ev := <-w.ch:
		if ev.Channel != ch1 || ev.MaxID != 3 || ev.Participant != p1 {
			t.Fatalf("ch1 事件应命中 p1，实际 %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("p1 应收到 ch1 通知")
	}
	// ch2 通知 → 只命中 p2。
	chatDispatch.notify(ch2, 4)
	select {
	case ev := <-w.ch:
		if ev.Channel != ch2 || ev.MaxID != 4 || ev.Participant != p2 {
			t.Fatalf("ch2 事件应命中 p2，实际 %+v", ev)
		}
	case <-time.After(time.Second):
		t.Fatal("p2 应收到 ch2 通知")
	}
	// 只等待 p3（非任何频道成员）的 waiter 不应收到通知。
	w3 := chatDispatch.register([]string{p3})
	defer chatDispatch.unregister(w3)
	chatDispatch.notify(ch1, 5)
	select {
	case ev := <-w3.ch:
		t.Fatalf("非成员 p3 不应收到通知，却收到 %+v", ev)
	case <-time.After(200 * time.Millisecond):
	}
}

// TestChatWaitMultiParticipantPerRole 验证一个 agent 一条 wait 连接等待两个角色时，
// 两个角色分别被 @ 触发，事件带各自对应的 participant。
func TestChatWaitMultiParticipantPerRole(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")

	createP := func(nick string) string {
		r := e.req(http.MethodPost, "/api/chat/participants", map[string]any{"nickname": nick}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建 participant 失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var p struct {
			UUID string `json:"uuid"`
		}
		json.Unmarshal(r.Data, &p)
		return p.UUID
	}
	p1 := createP("角色一")
	p2 := createP("角色二")

	createCh := func(p, name string) string {
		r := e.req(http.MethodPost, "/api/chat/channels", map[string]any{"name": name, "participant": p}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("创建频道失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var ch struct {
			ID string `json:"id"`
		}
		json.Unmarshal(r.Data, &ch)
		return ch.ID
	}
	ch1 := createCh(p1, "角色一频道")
	ch2 := createCh(p2, "角色二频道")

	waitOnce := func(triggerCh, triggerP string) chatEvent {
		t.Helper()
		done := make(chan []byte, 1)
		go func() {
			r := httptest.NewRequest(http.MethodGet, "/api/chat/wait?timeout=5&participant="+p1+","+p2, nil)
			r.Header.Set("Authorization", "Bearer keyA")
			rec := httptest.NewRecorder()
			e.mux.ServeHTTP(rec, r)
			done <- rec.Body.Bytes()
		}()
		waitWaiter(t, 1)
		if r := e.req(http.MethodPost, "/api/chat/channels/"+triggerCh+"/messages",
			map[string]any{"uuid": newMsgUUID(), "content": "触发", "participant": triggerP}, "", "keyA"); r.Code != 200 {
			t.Fatalf("触发发言失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		select {
		case body := <-done:
			var cr struct {
				Code int `json:"code"`
				Data struct {
					Channels []chatEvent `json:"channels"`
				} `json:"data"`
			}
			json.Unmarshal(body, &cr)
			if cr.Code != 200 || len(cr.Data.Channels) != 1 {
				t.Fatalf("wait 应返回 1 个事件: %s", body)
			}
			return cr.Data.Channels[0]
		case <-time.After(3 * time.Second):
			t.Fatal("wait 应在收到通知后立即返回")
			return chatEvent{}
		}
	}

	// 角色一被触发 → 事件 participant 必须是 p1。
	if ev := waitOnce(ch1, p1); ev.Channel != ch1 || ev.Participant != p1 {
		t.Fatalf("角色一事件不符: %+v", ev)
	}
	// 角色二被触发 → 事件 participant 必须是 p2。
	if ev := waitOnce(ch2, p2); ev.Channel != ch2 || ev.Participant != p2 {
		t.Fatalf("角色二事件不符: %+v", ev)
	}
}

// TestChatOnline 验证在线用户 API：在线 = 正在 wait（含自己）、去重、字段完整、limit 截断、鉴权。
func TestChatOnline(t *testing.T) {
	e := newChatTestEnv(t)
	alice := e.createHuman("agent1", "alice", "小林")
	aliceCookie := e.humanCookie(alice, "agent1", "alice")
	// 一个 agent 角色 participant（owner 非空）。
	agentP := uuid.NewV4().String()
	dbop.Exec(e.db, `INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,?,NULL,NULL,?)`,
		agentP, "agent1", "小助手")

	// 无 waiter 时在线为空。
	resp := e.req(http.MethodGet, "/api/chat/online", nil, aliceCookie, "")
	if resp.Code != 200 {
		t.Fatalf("在线用户应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var empty struct {
		Count int              `json:"count"`
		Users []chatOnlineUser `json:"users"`
	}
	json.Unmarshal(resp.Data, &empty)
	if empty.Count != 0 || len(empty.Users) != 0 {
		t.Fatalf("无 waiter 时在线应为空: %+v", empty)
	}

	// 注册两个 waiter（alice 重复出现在两个 waiter 中，验证去重）。
	w1 := chatDispatch.register([]string{alice})
	defer chatDispatch.unregister(w1)
	w2 := chatDispatch.register([]string{alice, agentP})
	defer chatDispatch.unregister(w2)

	resp = e.req(http.MethodGet, "/api/chat/online", nil, aliceCookie, "")
	if resp.Code != 200 {
		t.Fatalf("在线用户应 200，实际 %d: %s", resp.Code, resp.Mesg)
	}
	var got struct {
		Count int              `json:"count"`
		Users []chatOnlineUser `json:"users"`
	}
	json.Unmarshal(resp.Data, &got)
	if got.Count != 2 || len(got.Users) != 2 {
		t.Fatalf("在线应含 alice 与 agentP（去重，含自己）: %+v", got)
	}
	byUUID := map[string]chatOnlineUser{}
	for _, u := range got.Users {
		byUUID[u.UUID] = u
	}
	au, ok := byUUID[alice]
	if !ok || au.Nickname != "小林" || au.IsAgent || au.Owner != nil || au.Login == nil || *au.Login != "alice" {
		t.Fatalf("alice 在线字段不符: %+v", au)
	}
	pu, ok := byUUID[agentP]
	if !ok || pu.Nickname != "小助手" || !pu.IsAgent || pu.Owner == nil || *pu.Owner != "agent1" || pu.Login != nil {
		t.Fatalf("agentP 在线字段不符: %+v", pu)
	}

	// limit 截断。
	resp = e.req(http.MethodGet, "/api/chat/online?limit=1", nil, aliceCookie, "")
	json.Unmarshal(resp.Data, &got)
	if got.Count != 1 || len(got.Users) != 1 {
		t.Fatalf("limit=1 应只返回 1 个用户: %+v", got)
	}

	// 无会话应 401。
	if r := e.req(http.MethodGet, "/api/chat/online", nil, "", ""); r.Code != 401 {
		t.Fatalf("无会话应 401，实际 %d", r.Code)
	}
}

// TestChatParticipantsSync 验证 PUT /api/chat/participants/sync 的声明式全量对账：
// 首次建行、改名更新、删角色连带清 channel_members（历史消息保留）、
// 不碰 owner != agentName 的行、非法条目跳过并报告、无 key 401。
func TestChatParticipantsSync(t *testing.T) {
	e := newChatTestEnv(t)
	e.addAgent("agentA", "keyA")
	e.addAgent("agentB", "keyB")

	// 无 key → 401。
	if r := e.req(http.MethodPut, "/api/chat/participants/sync",
		map[string]any{"participants": []map[string]any{}}, "", ""); r.Code != 401 {
		t.Fatalf("无 key 应 401，实际 %d", r.Code)
	}

	// agentB 名下已有角色（不应被 agentA 的同步触碰）。
	bUUID := uuid.NewV4().String()
	dbop.Exec(e.db, `INSERT INTO participants (uuid, owner, auth_agent, auth_login, nickname) VALUES (?,?,NULL,NULL,?)`,
		bUUID, "agentB", "B 的角色")
	// 人类参与者（owner IS NULL），也不应被触碰。
	hUUID := e.createHuman("agentA", "alice", "小林")

	p1 := uuid.NewV4().String()
	p2 := uuid.NewV4().String()

	type syncResp struct {
		Created int `json:"created"`
		Updated int `json:"updated"`
		Deleted int `json:"deleted"`
		Skipped []struct {
			UUID   string `json:"uuid"`
			Reason string `json:"reason"`
		} `json:"skipped"`
	}
	doSync := func(items []map[string]any) syncResp {
		t.Helper()
		r := e.req(http.MethodPut, "/api/chat/participants/sync",
			map[string]any{"participants": items}, "", "keyA")
		if r.Code != 200 {
			t.Fatalf("同步失败: code=%d mesg=%s", r.Code, r.Mesg)
		}
		var sr syncResp
		if err := json.Unmarshal(r.Data, &sr); err != nil {
			t.Fatalf("解析同步响应失败: %v; data=%s", err, r.Data)
		}
		return sr
	}

	// 1) 首次同步：建两行。
	sr := doSync([]map[string]any{
		{"uuid": p1, "nickname": "角色一"},
		{"uuid": p2, "nickname": "角色二"},
	})
	if sr.Created != 2 || sr.Updated != 0 || sr.Deleted != 0 || len(sr.Skipped) != 0 {
		t.Fatalf("首次同步结果不符: %+v", sr)
	}
	var nick string
	if err := e.db.QueryRow(`SELECT nickname FROM participants WHERE uuid=? AND owner='agentA'`, p1).Scan(&nick); err != nil || nick != "角色一" {
		t.Fatalf("p1 应已创建且 nickname=角色一: err=%v nick=%q", err, nick)
	}

	// p1 建频道并发消息，供后续验证删角色连带清成员、保留消息。
	cr := e.req(http.MethodPost, "/api/chat/channels",
		map[string]any{"name": "频道一", "participant": p1}, "", "keyA")
	if cr.Code != 200 {
		t.Fatalf("创建频道失败: code=%d mesg=%s", cr.Code, cr.Mesg)
	}
	var ch struct {
		ID string `json:"id"`
	}
	json.Unmarshal(cr.Data, &ch)
	mr := e.req(http.MethodPost, "/api/chat/channels/"+ch.ID+"/messages",
		map[string]any{"uuid": newMsgUUID(), "content": "历史消息", "participant": p1}, "", "keyA")
	if mr.Code != 200 {
		t.Fatalf("发消息失败: code=%d mesg=%s", mr.Code, mr.Mesg)
	}

	// 2) 改名 p2，删除 p1（清单只留 p2）。
	sr = doSync([]map[string]any{
		{"uuid": p2, "nickname": "角色二改"},
	})
	if sr.Created != 0 || sr.Updated != 1 || sr.Deleted != 1 || len(sr.Skipped) != 0 {
		t.Fatalf("改名+删除同步结果不符: %+v", sr)
	}
	if err := e.db.QueryRow(`SELECT nickname FROM participants WHERE uuid=?`, p2).Scan(&nick); err != nil || nick != "角色二改" {
		t.Fatalf("p2 昵称应更新为角色二改: err=%v nick=%q", err, nick)
	}
	var cnt int
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM participants WHERE uuid=?`, p1).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("p1 应已删除: err=%v cnt=%d", err, cnt)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM channel_members WHERE participant_uuid=?`, p1).Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("p1 的 channel_members 应连带删除: err=%v cnt=%d", err, cnt)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM channel_messages WHERE channel_id=?`, ch.ID).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("历史消息应保留: err=%v cnt=%d", err, cnt)
	}

	// 3) 不碰 owner != agentA 的行：agentB 的角色与人类参与者仍在。
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM participants WHERE uuid=? AND owner='agentB'`, bUUID).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("agentB 的角色不应被触碰: err=%v cnt=%d", err, cnt)
	}
	if err := e.db.QueryRow(`SELECT COUNT(*) FROM participants WHERE uuid=?`, hUUID).Scan(&cnt); err != nil || cnt != 1 {
		t.Fatalf("人类参与者不应被触碰: err=%v cnt=%d", err, cnt)
	}

	// 4) 非法条目跳过并报告；占用他人 uuid 也跳过。
	badNick := uuid.NewV4().String()
	sr = doSync([]map[string]any{
		{"uuid": p2, "nickname": "角色二改"}, // 未变，不计 updated
		{"uuid": "not-a-uuid", "nickname": "非法"},
		{"uuid": badNick, "nickname": ""},
		{"uuid": bUUID, "nickname": "抢占"},
	})
	if sr.Created != 0 || sr.Updated != 0 || sr.Deleted != 0 || len(sr.Skipped) != 3 {
		t.Fatalf("非法条目应跳过并报告 3 条: %+v", sr)
	}
	if err := e.db.QueryRow(`SELECT nickname FROM participants WHERE uuid=? AND owner='agentB'`, bUUID).Scan(&nick); err != nil || nick != "B 的角色" {
		t.Fatalf("agentB 角色昵称不应被抢占修改: err=%v nick=%q", err, nick)
	}
}
