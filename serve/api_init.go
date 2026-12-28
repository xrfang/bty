package serve

import (
	"net/http"

	"go.xrfang.cn/act"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleInitGet 返回 users 表行数：0 = 尚未创建任何账号。
// 登录页据此判断跳转 /setup；用户创建已移出 Web（走 bty user 命令）。
func handleInitGet(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	var cnt int
	act.Assert(cf.DB().QueryRow(`SELECT COUNT(*) FROM users`).Scan(&cnt))
	return hap.Reply(http.StatusOK).WithData(cnt)
}

func registerInit() {
	hap.Register(api.New("/api/init").WithHandlers(
		handler.GET().WithActions(handleInitGet).WithHelp("获取系统用户数（0=尚未创建任何账号）"),
	))
}
