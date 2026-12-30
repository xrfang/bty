package gateway

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"time"

	"go.xrfang.cn/dbop/v2"
)

const (
	// gwDeviceCookieName 是 gateway 自有的设备 cookie 名。与 agent 侧的
	// device_<agent名> 刻意区分：cookie 不按端口隔离，同一 host 下若同名，
	// 直连 agent 登录会覆写/清除 gateway 会话，反之亦然。
	gwDeviceCookieName = "gw_device"
	// agentDeviceCookiePrefix 是 agent 侧 device cookie 名前缀，完整名为
	// "device_<agent名>"：cookie 只按 host 隔离、不区分端口，固定名会让同一
	// 浏览器在不同 agent 上的登录态互相覆盖（后登录者覆盖前者，两 tab 交替被踢）。
	agentDeviceCookiePrefix = "device_"
	// deviceIdleWindow 是 used 滑动窗口：超过该时长未被携带即视为过期。
	deviceIdleWindow = 5 * 86400
)

// agentDeviceCookieName 拼出指定 agent 的 device cookie 名。
// agent 名的字符集须落在 cookie-name 合法字符内（见 agentNameRe）。
func agentDeviceCookieName(agentName string) string {
	return agentDeviceCookiePrefix + agentName
}

// deviceIdentity 是 gateway 侧 device 表的 identity 内容。
//
// gateway 与 agent 共用同一张表结构，但 identity 的解释各自不同：
// agent 存 uid 的十进制串；gateway 存本 JSON——管理员授权与各 agent 的
// 用户身份都挂在同一行上（浏览器只持一个 gw_device）。
// chatSession 是 device.identity 里的聊天会话字段。
// agent/login 一并存入，便于日志与审计，无需每次回查 participants。
type chatSession struct {
	Participant string `json:"participant"` // participants.uuid
	Agent       string `json:"agent"`       // 登录来源 agent 名
	Login       string `json:"login"`       // 该 agent 侧登录名
	Since       int64  `json:"since"`       // 会话签发时间，unix 秒（30 天绝对上限起算点）
}

type deviceIdentity struct {
	// AdminUntil 非零表示本设备已通过 OTP 管理员登录，值为到期 unix 秒。
	AdminUntil int64 `json:"admin_until,omitempty"`
	// Agents 是 agent 名 → 该 agent 侧的用户 uid（十进制串）。
	Agents map[string]string `json:"agents,omitempty"`
	// Logins 是 agent 名 → 该 agent 侧登录名。仅用于聊天室未登记时页内补登记。
	Logins map[string]string `json:"logins,omitempty"`
	// Chat 是聊天会话；未登录聊天室时为空。
	Chat *chatSession `json:"chat,omitempty"`
}

// newDeviceUUID 生成 128 位随机 uuid（hex 编码）。
func newDeviceUUID() string {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b)
}

// marshalIdentity 把 identity 序列化为表内存储的 JSON 串。
func marshalIdentity(id *deviceIdentity) string {
	raw, err := json.Marshal(id)
	if err != nil {
		panic(err)
	}
	return string(raw)
}

// agentUID 取本设备在某 agent 名下的 uid；未登录返回空串。
func (id *deviceIdentity) agentUID(agentName string) string {
	if id == nil || id.Agents == nil {
		return ""
	}
	return id.Agents[agentName]
}

// isAdmin 判断本设备是否持有效管理员授权。
func (id *deviceIdentity) isAdmin(now time.Time) bool {
	return id != nil && id.AdminUntil > now.Unix()
}

// loadDeviceIdentity 读 uuid 对应行的 identity；不存在返回 nil。
func loadDeviceIdentity(uuid string) *deviceIdentity {
	if uuid == "" {
		return nil
	}
	rec := dbop.QueryRow(gwDB(), `SELECT identity FROM device WHERE uuid=?`, uuid)
	if rec == nil {
		return nil
	}
	var id deviceIdentity
	if err := json.Unmarshal([]byte(rec.Str("identity")), &id); err != nil {
		return nil
	}
	return &id
}

// bindDevice 把 identity 绑定到浏览器 uuid：uuid 已在表中则就地改写，
// 否则新建一行。返回实际生效的 uuid。uuid 不轮换。
func bindDevice(uuid, identity string) string {
	now := time.Now().Unix()
	if uuid != "" {
		res := dbop.Exec(gwDB(), `UPDATE device SET identity=?, used=? WHERE uuid=?`,
			identity, now, uuid)
		if n, _ := res.RowsAffected(); n > 0 {
			return uuid
		}
	}
	uuid = newDeviceUUID()
	dbop.Exec(gwDB(), `INSERT INTO device (uuid, identity, issued, used) VALUES (?,?,?,?)`,
		uuid, identity, now, now)
	return uuid
}

// unbindDevice 删除 uuid 对应的行。
func unbindDevice(uuid string) {
	if uuid == "" {
		return
	}
	dbop.Exec(gwDB(), `DELETE FROM device WHERE uuid=?`, uuid)
}

// setDeviceCookie 写入指定 agent 的 device cookie（值为该 agent 签发的 uuid）。
//
// 属性统一（Q8）：host-only、Path=/、HttpOnly、SameSite=Lax、会话 cookie
// （不设 Max-Age）——过期判定 100% 以服务端 device 表 used 滑动窗口为准。
func setDeviceCookie(w http.ResponseWriter, agentName, uuid string) {
	http.SetCookie(w, &http.Cookie{
		Name:     agentDeviceCookieName(agentName),
		Value:    uuid,
		Path:     "/",
		HttpOnly: true,
		Secure:   useTLS,
		SameSite: http.SameSiteLaxMode,
	})
}

// setGwDeviceCookie 写入 gw_device cookie（gateway 侧 uuid）。属性与 device 一致。
func setGwDeviceCookie(w http.ResponseWriter, uuid string) {
	http.SetCookie(w, &http.Cookie{
		Name:     gwDeviceCookieName,
		Value:    uuid,
		Path:     "/",
		HttpOnly: true,
		Secure:   useTLS,
		SameSite: http.SameSiteLaxMode,
	})
}

// clearGwDeviceCookie 清除 gw_device cookie。
func clearGwDeviceCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     gwDeviceCookieName,
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   useTLS,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   -1,
	})
}

// requestDeviceUUID 取请求携带的 gw_device cookie 值。
func requestDeviceUUID(r *http.Request) string {
	c, err := r.Cookie(gwDeviceCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

// deviceIdentityOf 取请求对应设备的身份；无 cookie 或查不到行返回 nil。
func deviceIdentityOf(r *http.Request) *deviceIdentity {
	return loadDeviceIdentity(requestDeviceUUID(r))
}

// deviceMiddleware 读 gw_device cookie 查表定身份。与 agent 侧同名同义：
// cookie 只是不透明句柄，身份真相在表里。
func deviceMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		uuid := requestDeviceUUID(r)
		if uuid == "" {
			next.ServeHTTP(w, r)
			return
		}
		next.ServeHTTP(w, r)
	})
}
