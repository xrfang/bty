package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleGetGwConn 返回当前到 gateway 的连接状态，供前端 sidebar 轮询显示。
//
// 返回字段：
//   - connected: 当前是否在线
//   - gateway_url: 已配置的 gateway URL（无论是否连接成功，URL 都返回，
//     便于前端 hover 显示"目标网关是哪里"）
//   - since: 本次状态变化时的 unix 时间戳（0 表示从未变化过）
//   - last_error: 最近一次失败原因；连接成功后清空
//
// 用户未注册到 gateway 时，connected=false 且 gateway_url=""——前端据此
// 隐藏图标（参见 sidebar.tsx 的 GatewayIcon 渲染条件）。
func handleGetGwConn(_ *arg.Args, _ http.ResponseWriter, _ *http.Request) any {
	s := getGwStatus()
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"connected":   s.Connected,
		"gateway_url": s.GatewayURL,
		"since":       s.Since,
		"last_error":  s.LastError,
		"agent_name":  selfAgentName,
	})
}

func registerGwConn() {
	hap.Register(api.New("/api/gwconn").WithHandlers(
		handler.GET().WithActions(handleGetGwConn).WithHelp("查询 Gateway 连接状态"),
	))
}
