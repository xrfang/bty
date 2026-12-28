package serve

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.xrfang.cn/dbop/v2"
)

const (
	// deviceCookiePrefix 是 device cookie 名前缀，完整名为 "device_<agent名>"：
	// cookie 只按 host 隔离、不区分端口，固定名会让同一浏览器在不同 agent 上的
	// 登录态互相覆盖（后登录者覆盖前者，两 tab 交替被踢）。
	deviceCookiePrefix = "device_"
	// deviceIdleWindow 是 used 滑动窗口：超过该时长未被携带即视为过期。
	deviceIdleWindow = 5 * 86400
)

// deviceCookieName 拼出本 agent 的 device cookie 名。
// 未注册（agent 名为空，直连单实例）时回退 "device"。
func deviceCookieName() string {
	if selfAgentName == "" {
		return "device"
	}
	return deviceCookiePrefix + selfAgentName
}

// newDeviceUUID 生成 128 位随机 uuid（hex 编码）。
func newDeviceUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// deviceIdentity 查 uuid 对应的身份；不存在返回空串。不做过期判定，供行存在性检查用。
func deviceIdentity(uuid string) string {
	if uuid == "" {
		return ""
	}
	rec := dbop.QueryRow(cf.DB(), `SELECT identity FROM device WHERE uuid=?`, uuid)
	if rec == nil {
		return ""
	}
	return rec.Str("identity")
}

// deviceLookup 查 uuid 的身份并判定是否过期。
//
// 过期语义只在服务端：used 超过滑动窗口即视为过期（cookie 不承载过期）。
// 未过期时刷新 used：携带即刷新。
func deviceLookup(uuid string) (identity string, ok bool) {
	if uuid == "" {
		return "", false
	}
	rec := dbop.QueryRow(cf.DB(), `SELECT identity, used FROM device WHERE uuid=?`, uuid)
	if rec == nil {
		return "", false
	}
	now := time.Now().Unix()
	if now-rec.Int("used") > deviceIdleWindow {
		return "", false
	}
	dbop.Exec(cf.DB(), `UPDATE device SET used=? WHERE uuid=?`, now, uuid)
	return rec.Str("identity"), true
}

// bindDevice 把 identity 绑定到 uuid：uuid 已存在则改写该行，否则插入新行。
// 返回实际生效的 uuid（uuid 为空时新建）。uuid 不轮换。
func bindDevice(uuid, identity string) string {
	now := time.Now().Unix()
	if uuid != "" {
		res := dbop.Exec(cf.DB(), `UPDATE device SET identity=?, used=? WHERE uuid=?`,
			identity, now, uuid)
		if n, _ := res.RowsAffected(); n > 0 {
			return uuid
		}
	}
	uuid = newDeviceUUID()
	dbop.Exec(cf.DB(), `INSERT INTO device (uuid, identity, issued, used) VALUES (?,?,?,?)`,
		uuid, identity, now, now)
	return uuid
}

// unbindDevice 删除 uuid 对应的行。
func unbindDevice(uuid string) {
	if uuid == "" {
		return
	}
	dbop.Exec(cf.DB(), `DELETE FROM device WHERE uuid=?`, uuid)
}

// isSecureReq 判断当前请求是否走 HTTPS（TLS 终止在 gateway 时看转发头）。
func isSecureReq(r *http.Request) bool {
	return r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

// setDeviceCookie 写入 device cookie。Secure 按请求判定：HTTPS 直连或经
// HTTPS gateway（数据面注入 X-Forwarded-Proto）时置位，纯 HTTP 直连不置位，
// 否则浏览器拒收 cookie 导致登录死循环。
// MaxAge 30 天：持久 cookie，避免浏览器崩溃/重启丢会话 cookie 导致 401；
// 真实过期由服务端 device 表滑动窗口控制，登出时随行删除。
func setDeviceCookie(w http.ResponseWriter, r *http.Request, uuid string) {
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName(),
		Value:    uuid,
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureReq(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   30 * 86400,
	})
}

// clearDeviceCookie 删除 device cookie，Secure 判定同 setDeviceCookie。
func clearDeviceCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     deviceCookieName(),
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   isSecureReq(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// identityFromUID 把 uid 转成 device 表的 identity 字符串（十进制）。
func identityFromUID(uid uint64) string {
	return strconv.FormatUint(uid, 10)
}

// uidFromIdentity 把 device 表的 identity 转成 uid；非法值返回 0。
func uidFromIdentity(identity string) uint64 {
	uid, err := strconv.ParseUint(identity, 10, 64)
	if err != nil {
		return 0
	}
	return uid
}

// gatewayPathMiddleware 标记请求来自 gateway 数据面（gwLn listener）。
// 仅用于"经 gateway 不允许直接登录"这类协议差异，身份一律查本 agent 的 device 表。
func gatewayPathMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r = r.WithContext(context.WithValue(r.Context(), viaGatewayCtxKey{}, true))
		next.ServeHTTP(w, r)
	})
}

// viaGatewayCtxKey 标记请求来自 gateway 数据面路径。
type viaGatewayCtxKey struct{}

// viaGateway 判断请求是否经由 gateway 数据面转发而来。
func viaGateway(r *http.Request) bool {
	v, _ := r.Context().Value(viaGatewayCtxKey{}).(bool)
	return v
}

// deviceCtxKey 是 device 中间件写入 uid 的 context key。
type deviceCtxKey struct{}

// deviceMiddleware 读 device cookie 查表得 uid 写入 request context。
// 查不到或已过期则视为未登录，不写 context。
func deviceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := r.Cookie(deviceCookieName())
		if err != nil || c.Value == "" {
			next.ServeHTTP(w, r)
			return
		}
		identity, ok := deviceLookup(c.Value)
		if !ok {
			next.ServeHTTP(w, r)
			return
		}
		uid := uidFromIdentity(identity)
		if uid == 0 {
			next.ServeHTTP(w, r)
			return
		}
		r = r.WithContext(context.WithValue(r.Context(), deviceCtxKey{}, uid))
		next.ServeHTTP(w, r)
	})
}

// uidFromRequest 取 device 中间件写入的 uid；未登录返回 0。
func uidFromRequest(r *http.Request) uint64 {
	uid, _ := r.Context().Value(deviceCtxKey{}).(uint64)
	return uid
}
