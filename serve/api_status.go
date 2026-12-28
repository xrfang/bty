package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleGetLLMStatus 返回当前系统是否就绪（聊天能否真正启动）。
// 普通已登录用户可调，用于前端在聊天页判断是否需要显示"未配置"遮罩。
func handleGetLLMStatus(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	data := map[string]any{"status": llmStatus()}
	return hap.Reply(http.StatusOK).WithData(data)
}

func registerStatus() {
	hap.Register(api.New("/api/status").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetLLMStatus).WithHelp("查询LLM聊天可用性（普通用户可调）")))
}
