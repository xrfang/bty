package gateway

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
	"uuid"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// chatParticipant 是人参与者（participants 表）的对外视图。
type chatParticipant struct {
	UUID     string `json:"uuid"`
	Nickname string `json:"nickname"`
}

// lookupParticipant 按 (auth_agent, auth_login) 查人参与者；未登记返回 nil。
func lookupParticipant(authAgent, authLogin string) *chatParticipant {
	rec := dbop.QueryRow(gwDB(),
		`SELECT uuid, nickname FROM participants WHERE auth_agent=? AND auth_login=?`,
		authAgent, authLogin)
	if rec == nil {
		return nil
	}
	return &chatParticipant{UUID: rec.Str("uuid"), Nickname: rec.Str("nickname")}
}

// registerParticipant 幂等登记人参与者：已存在则返回既有行，否则插入新行。
// 并发登记时唯一索引会挡住重复插入，OR IGNORE 后统一回查。
func registerParticipant(authAgent, authLogin, nickname string) *chatParticipant {
	dbop.Exec(gwDB(),
		`INSERT OR IGNORE INTO participants (uuid, owner, auth_agent, auth_login, nickname)
		 VALUES (?, NULL, ?, ?, ?)`,
		uuid.NewV4().String(), authAgent, authLogin, nickname)
	return lookupParticipant(authAgent, authLogin)
}

// validateNickname 校验聊天昵称，返回空串表示合法，否则返回错误文案。
func validateNickname(nickname string) string {
	if nickname == "" {
		return "昵称不能为空"
	}
	if utf8.RuneCountInString(nickname) > 32 {
		return "昵称不能超过 32 个字符"
	}
	for _, r := range nickname {
		if unicode.IsControl(r) {
			return "昵称不能包含控制字符"
		}
	}
	return ""
}

// handleChatLogin 校验凭据后判断该用户是否已登记为参与者。
// 已登记：返回 participant 与跳转地址；未登记：registered=false，前端引导取昵称。
func handleChatLogin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := arg.Get[string](a, "login")
	passwd := arg.Get[string](a, "passwd")
	agentName := arg.Get[string](a, "agent_name")

	if _, _, failReply := verifyAgentLogin(r, agentName, login, passwd, "/api/chat/login"); failReply != nil {
		return failReply
	}

	p := lookupParticipant(agentName, login)
	if p == nil {
		// 未登记：仍记录本设备在该 agent 侧的登录名并下发 cookie，
		// 否则 /chatroom 的 /api/chat/me 因 Logins 为空返回 no_session，把用户弹回登录页。
		recordChatLogin(w, r, agentName, login)
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"success":    true,
			"registered": false,
		})
	}
	// 已登记：签发聊天会话（写 identity.Chat + 下发 gw_device）。
	bindChatSession(w, r, p.UUID, agentName, login)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"success":     true,
		"registered":  true,
		"participant": p,
		"redirect":    "/chatroom",
	})
}

// handleChatRegister 校验凭据后为未登记的人参与者取昵称并登记；已登记则幂等返回。
func handleChatRegister(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := arg.Get[string](a, "login")
	passwd := arg.Get[string](a, "passwd")
	agentName := arg.Get[string](a, "agent_name")
	nickname := strings.TrimSpace(arg.Get[string](a, "nickname"))
	if msg := validateNickname(nickname); msg != "" {
		return hap.Reply(http.StatusBadRequest).WithHelp(msg)
	}

	if _, _, failReply := verifyAgentLogin(r, agentName, login, passwd, "/api/chat/register"); failReply != nil {
		return failReply
	}

	// 并发登记时唯一索引会挡住重复插入，OR IGNORE 后统一回查，保证幂等。
	p := registerParticipant(agentName, login, nickname)
	// 登记成功：签发聊天会话（写 identity.Chat + 下发 gw_device）。
	bindChatSession(w, r, p.UUID, agentName, login)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"success":     true,
		"participant": p,
		"redirect":    "/chatroom",
	})
}

func apiChatroom() {
	hap.Register(api.New("/api/chat/login").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("login").IsRequired().WithHelp("登录名"),
			param.New[string]("passwd").IsRequired().WithHelp("密码"),
			param.New[string]("agent_name").IsRequired().WithHelp("agent 名称"),
		).WithActions(handleChatLogin).WithHelp("聊天室登录：校验凭据并判断是否已登记参与者"),
	))

	hap.Register(api.New("/api/chat/register").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("login").IsRequired().WithHelp("登录名"),
			param.New[string]("passwd").IsRequired().WithHelp("密码"),
			param.New[string]("agent_name").IsRequired().WithHelp("agent 名称"),
			param.New[string]("nickname").IsRequired().WithHelp("聊天昵称"),
		).WithActions(handleChatRegister).WithHelp("聊天室登记：为未登记用户取昵称并写入参与者表"),
	))
}
