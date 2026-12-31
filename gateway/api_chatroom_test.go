package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newTestParticipantDB 在临时库上建 participants 表并挂到 gwDBVar。
func newTestParticipantDB(t *testing.T) {
	t.Helper()
	db := newTestDeviceDB(t)
	_, err := db.Exec(`CREATE TABLE participants (
		uuid TEXT PRIMARY KEY,
		owner TEXT,
		auth_agent TEXT,
		auth_login TEXT,
		nickname TEXT NOT NULL,
		created INTEGER NOT NULL DEFAULT (unixepoch())
	)`)
	if err != nil {
		t.Fatalf("建 participants 表失败: %v", err)
	}
	if _, err := db.Exec(`CREATE UNIQUE INDEX idx_participants_auth
		ON participants(auth_agent, auth_login) WHERE auth_agent IS NOT NULL`); err != nil {
		t.Fatalf("建 participants 唯一索引失败: %v", err)
	}
}

func TestValidateNickname(t *testing.T) {
	cases := []struct {
		in   string
		want string // 空串=合法
	}{
		{"", "昵称不能为空"},
		{"小林", ""},
		{"a", ""},
		{"\n", "昵称不能包含控制字符"},
		{"a\tb", "昵称不能包含控制字符"},
		{strings.Repeat("字", 33), "昵称不能超过 32 个字符"},
		{strings.Repeat("字", 32), ""},
	}
	for _, c := range cases {
		if got := validateNickname(c.in); got != c.want {
			t.Errorf("validateNickname(%q)=%q，期望 %q", c.in, got, c.want)
		}
	}
}

func TestRegisterParticipantIdempotent(t *testing.T) {
	newTestParticipantDB(t)

	if p := lookupParticipant("agent1", "alice"); p != nil {
		t.Fatalf("未登记应返回 nil，实际 %+v", p)
	}

	p := registerParticipant("agent1", "alice", "小林")
	if p == nil || p.Nickname != "小林" || p.UUID == "" {
		t.Fatalf("首次登记应返回新参与者，实际 %+v", p)
	}

	// 重复登记：幂等返回同一行，昵称不被覆盖。
	again := registerParticipant("agent1", "alice", "别的昵称")
	if again == nil || again.UUID != p.UUID || again.Nickname != "小林" {
		t.Fatalf("重复登记应幂等返回原行，实际 %+v", again)
	}

	// 不同 (auth_agent, auth_login) 是不同参与者。
	other := registerParticipant("agent2", "alice", "小林")
	if other == nil || other.UUID == p.UUID {
		t.Fatalf("不同 agent 的同名登录应是不同参与者，实际 %+v", other)
	}
}

// TestChatLoginUnregisteredRecordsLogins 验证：未登记用户走 /api/chat/login 后，
// device.identity.Logins 被写入且下发 gw_device cookie，使 /api/chat/me 返回
// not_registered（页内取昵称）而不是 no_session（弹回登录页）。
func TestChatLoginUnregisteredRecordsLogins(t *testing.T) {
	newTestParticipantDB(t)

	// 模拟 /api/chat/login 未登记分支：记录 Logins 并下发 cookie。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/login", nil)
	recordChatLogin(rec, req, "agent1", "alice")

	var gw *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == gwDeviceCookieName {
			gw = c
		}
	}
	if gw == nil {
		t.Fatal("未登记分支应下发 gw_device cookie")
	}

	// 后续 /api/chat/me 携带该 cookie，应识别为 not_registered。
	meReq := httptest.NewRequest(http.MethodGet, "/api/chat/me", nil)
	meReq.AddCookie(gw)
	id, ae := resolveChatIdentity(meReq, "")
	if id != nil {
		t.Fatalf("未登记不应解析出身份，实际 %+v", id)
	}
	if ae == nil || ae.reason != "not_registered" {
		t.Fatalf("应返回 not_registered，实际 %+v", ae)
	}
}

// TestChatLoginClearsStaleChat 验证：participants 被清空后，设备行里残留的悬空
// identity.Chat 会被未登记登录清掉，/api/chat/me 返回 not_registered 而非 no_session。
func TestChatLoginClearsStaleChat(t *testing.T) {
	newTestParticipantDB(t)

	// 先造一个带悬空 Chat 的设备行（participant 已不存在）。
	staleUUID := bindDevice("", marshalIdentity(&deviceIdentity{
		Logins: map[string]string{"agent1": "alice"},
		Chat: &chatSession{
			Participant: "00000000-0000-4000-8000-000000000000",
			Agent:       "agent1",
			Login:       "alice",
			Since:       time.Now().Unix(),
		},
	}))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/login", nil)
	req.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: staleUUID})
	recordChatLogin(rec, req, "agent1", "alice")

	meReq := httptest.NewRequest(http.MethodGet, "/api/chat/me", nil)
	meReq.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: staleUUID})
	id, ae := resolveChatIdentity(meReq, "")
	if id != nil {
		t.Fatalf("悬空 Chat 应被清除，实际仍解析出身份 %+v", id)
	}
	if ae == nil || ae.reason != "not_registered" {
		t.Fatalf("应返回 not_registered，实际 %+v", ae)
	}
}

// TestChatFirstLoginFlow 模拟"清空 participants 后首次登录"的完整链路：
// 悬空 Chat → 未登记登录(recordChatLogin) → /api/chat/me 得 not_registered →
// 取昵称登记(registerParticipant+bindChatSession) → /api/chat/me 得身份。
func TestChatFirstLoginFlow(t *testing.T) {
	newTestParticipantDB(t)

	// 设备行带悬空 Chat（participant 已被清空）。
	uuid := bindDevice("", marshalIdentity(&deviceIdentity{
		Logins: map[string]string{"agent1": "alice"},
		Chat: &chatSession{
			Participant: "00000000-0000-4000-8000-000000000000",
			Agent:       "agent1", Login: "alice", Since: time.Now().Unix(),
		},
	}))

	// 1) 未登记登录：清悬空 Chat，写 Logins。
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/chat/login", nil)
	req.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: uuid})
	recordChatLogin(rec, req, "agent1", "alice")

	meReq := httptest.NewRequest(http.MethodGet, "/api/chat/me", nil)
	meReq.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: uuid})
	if id, ae := resolveChatIdentity(meReq, ""); id != nil || ae == nil || ae.reason != "not_registered" {
		t.Fatalf("未登记应得 not_registered，实际 id=%+v ae=%+v", id, ae)
	}

	// 2) 取昵称登记：建 participant + 签发 Chat。
	p := registerParticipant("agent1", "alice", "阿丽")
	if p == nil {
		t.Fatal("登记应返回 participant")
	}
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/api/chat/register", nil)
	req2.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: uuid})
	bindChatSession(rec2, req2, p.UUID, "agent1", "alice")

	meReq2 := httptest.NewRequest(http.MethodGet, "/api/chat/me", nil)
	meReq2.AddCookie(&http.Cookie{Name: gwDeviceCookieName, Value: uuid})
	id, ae := resolveChatIdentity(meReq2, "")
	if id == nil || id.UUID != p.UUID || id.Nickname != "阿丽" {
		t.Fatalf("登记后应解析出身份，实际 id=%+v ae=%+v", id, ae)
	}
}
