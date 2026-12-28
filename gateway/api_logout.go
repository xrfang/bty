package gateway

import (
	"net/http"
)

// handleGwLogout 删除本设备的 device 行（切断所有 agent 登录态与管理员授权）
// 并清除 cookie，随后 302 跳转到 return 参数（默认 /）。
func handleGwLogout(w http.ResponseWriter, r *http.Request) {
	returnTo := r.URL.Query().Get("return")
	if returnTo == "" {
		returnTo = "/"
	}
	unbindDevice(requestDeviceUUID(r))
	clearGwDeviceCookie(w)
	http.Redirect(w, r, returnTo, http.StatusFound)
}

func apiLogout() {
	// 用裸 http.HandleFunc 注册，因为 hap 框架的 handler 签名与 302 redirect 不太匹配。
	http.HandleFunc("/api/logout", handleGwLogout)
}
