package serve

import (
	"net/http"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleGetChatParams GET /api/chat-params — 读取聊天默认参数（单行 JSON）。
func handleGetChatParams(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	var val string
	if err := cf.DB().QueryRow("SELECT val FROM config WHERE key=?", chatParamsKey).Scan(&val); err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("聊天默认参数尚未初始化")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"val": val})
}

// handleSetChatParams POST /api/chat-params — 更新聊天默认参数。
func handleSetChatParams(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	val := arg.Get[string](a, "val")
	dbop.Exec(cf.DB(), "UPDATE config SET val=? WHERE key=?", val, chatParamsKey)
	return handleGetChatParams(a, w, r)
}

func registerChatParams() {
	hap.Register(api.New("/api/chat-params").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetChatParams).WithHelp("读取聊天默认参数"),
		handler.POST().WithParams(
			param.New[string]("val").WithHelp("参数 JSON 全文"),
		).WithActions(requireAdmin, handleSetChatParams).WithHelp("更新聊天默认参数"),
	))
}
