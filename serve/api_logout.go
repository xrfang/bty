package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleLogout 登出：删本 agent device 表中当前 uuid 的行 + 清 device cookie。
// 直连与经 gateway 路径同义：device cookie 里是 agent 自己签发的 uuid，
// 该行只存在于本 agent 的 device 表里，清 cookie 的 Set-Cookie 经数据面
// 纯转发原样到达浏览器。
func handleLogout(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if c, err := r.Cookie(deviceCookieName()); err == nil {
		unbindDevice(c.Value)
	}
	clearDeviceCookie(w, r)
	return hap.Reply(http.StatusOK)
}

func registerLogout() {
	hap.Register(api.New("/api/logout").WithHandlers(
		handler.GET().WithActions(handleLogout).WithHelp("登出系统"),
	))
}
