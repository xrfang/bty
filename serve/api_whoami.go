package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleWhoAmI 返回当前 serve 进程对应的 agent 名字，供前端渲染身份。
//
// 白金定律分层：
//   - agent 名字来源：后端权威，由 selfAgentName 决定（启动时一次性从 config 表
//     agent.name 加载，运行中不变），与请求来源无关
//   - 访问入口判断（直连 127.0.0.1 还是经 gateway 转发）：前端用
//     window.location.hostname 判断——浏览器地址栏是本地信息，不受 RemoteAddr /
//     NAT 污染影响；后端不做此判断
//
// 未注册到 gateway 时返回空串，前端据此显示 Bot.any。
//
// 不要求 token：agent 名字不是敏感信息，前端需要它在登录前就能渲染正确身份。
func handleWhoAmI(_ *arg.Args, _ http.ResponseWriter, _ *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"name": selfAgentName})
}

func registerWhoAmI() {
	hap.Register(api.New("/api/whoami").WithHandlers(
		handler.GET().WithActions(handleWhoAmI).WithHelp("返回当前 serve 进程对应的 agent 名字"),
	))
}
