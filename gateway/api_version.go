package gateway

import (
	"net/http"

	"bty/internal"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// 登录页也需要获知部署版本，因此不要求登录。
func handleGetVersion(_ *arg.Args, _ http.ResponseWriter, _ *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"version": internal.Version(), "hash": internal.Hash()})
}

func registerVersion() {
	hap.Register(api.New("/api/version").WithHandlers(
		handler.GET().WithActions(handleGetVersion).WithHelp("查询当前部署版本"),
	))
}
