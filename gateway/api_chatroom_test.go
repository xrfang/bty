package gateway

import (
	"strings"
	"testing"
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
