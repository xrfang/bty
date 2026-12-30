package gateway

import (
	"context"
	"net"
	"net/http"
	"strconv"
	"time"

	"bty/internal/gwproto"
	"bty/internal/ratelimit"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	"go.xrfang.cn/yal"
)

// loginLimiter 限制 /api/select 的凭据尝试频率：(agent_name, login, ip) 三元组，
// 单实例 1 分钟 5 次。仅数"凭据错误"失败；agent_offline / comm_failed 不计数，
// 成功登录后 reset 清空（防"已知密码 DoS"）。
var loginLimiter = ratelimit.New(time.Minute, 5)

// verifyAgentLogin 校验 agent 在线且凭据有效，供 /api/select 与聊天室登录共用。
// 成功返回命中的 agentConn 与 auth reply 并清空该 key 的限流计数；失败返回 hap 失败响应。
// op 是调用方端点名，仅用于失败日志。
func verifyAgentLogin(r *http.Request, agentName, login, passwd, op string) (*agentConn, *gwproto.AuthReplyData, any) {
	ip := clientIP(r.RemoteAddr)

	agentsMu.RLock()
	ac := agents[agentName]
	agentsMu.RUnlock()

	fail := func(code int, mesg string) any {
		return hap.Reply(code).WithHelp(mesg)
	}
	// 登录失败日志：凭据错误 / agent 离线 / 通信失败 / 限流，用于后续联动第三方工具。
	// 不记录 passwd，避免敏感信息进日志；RemoteAddr 含端口，IP 维度足够限流关联。
	logFail := func(reason string) {
		yal.Log("gateway: {{op}} 失败 reason={{reason}} agent={{agent_name}} login={{login}} ip={{ip}}",
			"op", op, "reason", reason, "agent_name", agentName, "login", login, "ip", r.RemoteAddr)
	}

	if ac == nil {
		logFail("agent_offline")
		return nil, nil, fail(502, "agent 已离线")
	}

	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
	defer cancel()
	reply, err := ac.sendAuthVerify(ctx, login, passwd)
	if err != nil || reply == nil {
		logFail("comm_failed")
		return nil, nil, fail(502, "agent 已离线")
	}
	if !reply.Success {
		// 仅在凭据错误时递增计数；limit 满了不再递增，只返回 429。
		if !loginLimiter.Allow(loginKey(agentName, login, ip)) {
			logFail("rate_limited")
			return nil, nil, fail(http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		}
		logFail("invalid_credentials")
		return nil, nil, fail(402, "凭据错误")
	}

	// 成功登录：清空该 key 的计数，防"已知密码 DoS"。
	loginLimiter.Reset(loginKey(agentName, login, ip))
	return ac, reply, nil
}

// handleSelect 对指定 agent 重新广播一次凭据验证，成功则把该 agent 侧的
// uid 写入本设备 device 行，并返回前端跳转地址。
// 不复用登录时的验证结果：确保 agent 此刻在线且凭据有效。
func handleSelect(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := arg.Get[string](a, "login")
	passwd := arg.Get[string](a, "passwd")
	agentName := arg.Get[string](a, "agent_name")

	ac, reply, failReply := verifyAgentLogin(r, agentName, login, passwd, "/api/select")
	if failReply != nil {
		return failReply
	}

	// gw_device 是浏览器当前的 gateway 侧 uuid（下游用于绑定设备身份）。
	gwUUID := requestDeviceUUID(r)

	// 记录本设备在各 agent 侧的身份：agent 登录成功即在此写入（Q7）。
	identity := loadDeviceIdentity(gwUUID)
	if identity == nil {
		identity = &deviceIdentity{}
	}
	if identity.Agents == nil {
		identity.Agents = map[string]string{}
	}
	identity.Agents[agentName] = reply.Identity
	if identity.Logins == nil {
		identity.Logins = map[string]string{}
	}
	identity.Logins[agentName] = login
	// 若该 (auth_agent, auth_login) 已登记 participant，顺带写入聊天会话；
	// 否则用户从 gateway 登录后进 /chatroom 会陷入 401 循环。
	if p := lookupParticipant(agentName, login); p != nil {
		identity.Chat = &chatSession{
			Participant: p.UUID,
			Agent:       agentName,
			Login:       login,
			Since:       time.Now().Unix(),
		}
	}
	gwUUID = bindDevice(gwUUID, marshalIdentity(identity))
	setGwDeviceCookie(w, gwUUID)
	// agent 侧 device uuid 由 agent 签发，gateway 只负责种下 cookie。
	setDeviceCookie(w, agentName, reply.DeviceUUID)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"success":  true,
		"redirect": buildDataRedirect(r, ac.dataPort),
	})
}

func apiSelect() {
	hap.Register(api.New("/api/select").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("login").IsRequired().WithHelp("登录名"),
			param.New[string]("passwd").IsRequired().WithHelp("密码"),
			param.New[string]("agent_name").IsRequired().WithHelp("agent 名称"),
		).WithActions(handleSelect).WithHelp("选择 agent 并种下 token cookie"),
	))
}

// loginKey 拼接限流 key：三元组 (agent_name, login, ip)。
// 三元组设计意图：不同 agent 各自的用户表应独立计数，避免攻击 A agent 误锁
// B agent 上的合法用户；不同 login 不同账号也应独立。
func loginKey(agentName, login, ip string) string {
	return agentName + "\x00" + login + "\x00" + ip
}

// clientIP 从 RemoteAddr（"host:port" 格式）拆出纯 IP。
// IPv6 字面量 [::1]:port 由 SplitHostPort 正确处理。
func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// buildDataRedirect 拼接指向 agent 数据面端口的 URL。
// r.Host 含 gateway 控制面端口（"host:control_port"），需先 net.SplitHostPort
// 拆出纯 hostname 再拼 data_port；否则会产出 host:8443:18080 这种非法 URL。
// IPv6 字面量 [::1]:port 也由 SplitHostPort 正确处理。
// scheme 由 --https 驱动的 useTLS 决定（不再依赖 r.TLS != nil，nginx/caddy
// 等反代终止 TLS 的部署会让 r.TLS 始终为 nil，会误判为 http）。
func buildDataRedirect(r *http.Request, dataPort int) string {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	return scheme + "://" + host + ":" + strconv.Itoa(dataPort) + "/"
}
