package serve

import (
	"net"
	"net/http"
	"time"

	"bty/internal"
	"bty/internal/ratelimit"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// loginLimiter 限制 /api/login 的凭据尝试频率：(login, ip) 二元组，1 分钟 5 次。
// 入口计数、成功登录即 reset 清零，因此等价于只累计失败尝试；清零是为了防
// "已知密码 DoS" —— 否则知道密码的攻击者可以反复刷，把合法用户挡在 429 外。
// 二元组设计让爆破某个账号不会连带锁死同 IP 下其他账号的合法用户。
var loginLimiter = ratelimit.New(time.Minute, 5)

// loginKey 拼接限流 key：(login, ip)。
func loginKey(login, ip string) string {
	return login + "\x00" + ip
}

// clientIP 从 RemoteAddr（"host:port" 格式）拆出纯 IP。
// IPv6 字面量 [::1]:port 由 SplitHostPort 正确处理。
// 不信任 X-Forwarded-For：直连部署下它由客户端随意伪造，用真实对端地址。
func clientIP(remoteAddr string) string {
	host, _, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteAddr
	}
	return host
}

// handleLogin 校验凭据并把身份绑定到当前浏览器的 device uuid。
//
// 绑定（而非签发新 token）的关键：同一个 uuid 行被就地改写，旧身份立即失效，
// 不存在"旧凭据还活着"的窗口。请求不带 device cookie 时新建 uuid 并种 cookie。
func handleLogin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := arg.Get[string](a, "login")
	passwd := arg.Get[string](a, "passwd")
	if !isSystemInitialized() {
		return hap.Reply(http.StatusServiceUnavailable).WithHelp("系统未初始化")
	}
	// 经 gateway 路径不允许直接登录：登录统一走 gateway 的 /api/select，
	// 由 gateway 种下 agent 签发的 device cookie 后再访问本 agent。
	if viaGateway(r) {
		return hap.Reply(http.StatusForbidden).WithHelp("经 gateway 访问时请在 gateway 页面登录")
	}
	// 爆破防护：按 (login, ip) 计数，达上限直接 429，不再查库。
	key := loginKey(login, clientIP(r.RemoteAddr))
	if !loginLimiter.Allow(key) {
		return hap.Reply(http.StatusTooManyRequests).WithHelp("尝试过于频繁，请稍后再试")
	}
	u := dbop.QueryRow(cf.DB(), "SELECT id, passwd FROM users WHERE login=?", login)
	if u == nil || !internal.VerifyPassword(u.Str("passwd"), passwd) {
		clearDeviceCookie(w, r)
		return hap.Reply(http.StatusForbidden).WithHelp("用户名或密码错误")
	}
	uuid := ""
	if c, err := r.Cookie(deviceCookieName()); err == nil {
		uuid = c.Value
	}
	uuid = bindDevice(uuid, identityFromUID(u.Uint("id")))
	setDeviceCookie(w, r, uuid)
	// 成功即清零：避免"已知密码 DoS"——攻击者用正确密码反复失败登录
	// 占满名额，把合法用户挡在 429 之外。
	loginLimiter.Reset(key)
	return hap.Reply(http.StatusOK)
}

func registerLogin() {
	hap.Register(api.New("/api/login").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("login").IsRequired().WithHelp("登录名"),
			param.New[string]("passwd").IsRequired().WithHelp("密码"),
		).WithActions(handleLogin).WithHelp("登录系统"),
	))
}
