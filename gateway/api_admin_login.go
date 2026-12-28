package gateway

import (
	"net/http"
	"time"

	"bty/internal/ratelimit"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// adminLoginLimiter 限制 /api/admin/login 的尝试频率：6 位 TOTP 空间小，
// 不限流会被公网爆破。每 IP 每分钟 5 次。
var adminLoginLimiter = ratelimit.New(time.Minute, 5)

// adminSessionTTL 管理员会话有效期（授权写在 device 表的 AdminUntil 字段）。
const adminSessionTTL = time.Hour

// isAdminRequest 判断请求对应的设备是否持有效管理员授权。
func isAdminRequest(r *http.Request) bool {
	return deviceIdentityOf(r).isAdmin(time.Now())
}

// handleAdminLogin 验证 6 位 TOTP，成功则把管理员授权写进 device 表。
//
// 授权不再放在 cookie 里：cookie 只有 device 一个，身份真相在服务端表里，
// 浏览器拿到的只是不透明 uuid。
func handleAdminLogin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	ip := clientIP(r.RemoteAddr)
	if !adminLoginLimiter.Allow(ip) {
		return hap.Reply(http.StatusTooManyRequests).WithHelp("尝试过于频繁，请稍后再试")
	}
	if otpSec == "" {
		return hap.Reply(http.StatusInternalServerError).WithHelp("OTP secret 未配置")
	}
	code := arg.Get[string](a, "token")
	valid, err := totp.ValidateCustom(code, otpSec, time.Now(), totp.ValidateOpts{
		Period:    30,
		Skew:      1,
		Digits:    otp.DigitsSix,
		Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil || !valid {
		return hap.Reply(http.StatusUnauthorized).WithHelp("OTP 码校验失败")
	}
	// 成功登录：清空该 IP 计数，防"已知 OTP DoS"。
	adminLoginLimiter.Reset(ip)
	// 登录本身即一次 OTP 验证，同时授予短授权，避免前端误以为已有短授权而被服务端 401
	setShortAuthCookie(w, time.Now())

	uuid := requestDeviceUUID(r)
	identity := loadDeviceIdentity(uuid)
	if identity == nil {
		identity = &deviceIdentity{}
	}
	identity.AdminUntil = time.Now().Add(adminSessionTTL).Unix()
	uuid = bindDevice(uuid, marshalIdentity(identity))
	setGwDeviceCookie(w, uuid)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

// apiAdminLogin 注册管理员登录路由。
func apiAdminLogin() {
	hap.Register(api.New("/api/admin/login").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("token").IsRequired().WithHelp("6 位 TOTP 码"),
		).WithActions(handleAdminLogin).WithHelp("OTP 管理员登录，写入 device 表授权"),
	))
	hap.Register(api.New("/api/admin/status").WithHandlers(
		handler.GET().WithActions(handleAdminStatus).WithHelp("探测管理员授权状态"),
	))
	hap.Register(api.New("/api/admin/logout").WithHandlers(
		handler.POST().WithActions(handleAdminLogout).WithHelp("退出管理员会话，清除授权"),
	))
}

// handleAdminLogout 清除本设备的管理员授权（不影响各 agent 的登录态）。
func handleAdminLogout(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uuid := requestDeviceUUID(r)
	identity := loadDeviceIdentity(uuid)
	if identity != nil {
		identity.AdminUntil = 0
		bindDevice(uuid, marshalIdentity(identity))
	}
	return hap.Reply(http.StatusOK)
}

// handleAdminStatus 探测当前请求是否已持有效管理员授权。
func handleAdminStatus(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"authenticated": isAdminRequest(r)})
}
