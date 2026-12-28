package serve

import (
	"database/sql"
	"net/http"

	"bty/assets"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// chatPromptKey 是聊天底座提示词在 config 表中的键名。
const chatPromptKey = "chat.prompt"

// ensureChatPrompt 注册聊天底座提示词配置行：不存在则写入默认值，已存在不覆盖
// （保护管理界面已配置的值）。usage 留空：该行由专用管理界面维护，
// 不出现在工具配置列表，也不可经通用 config-keys API 修改。
func ensureChatPrompt(db *sql.DB) {
	var val string
	if db.QueryRow("SELECT val FROM config WHERE key=?", chatPromptKey).Scan(&val) == nil {
		return
	}
	dbop.Exec(db, "INSERT INTO config (key, val) VALUES (?, ?)", chatPromptKey, assets.ChatPrompt())
}

// handleGetChatPrompt GET /api/chat-prompt — 读取聊天底座提示词。
func handleGetChatPrompt(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	var val string
	if err := cf.DB().QueryRow("SELECT val FROM config WHERE key=?", chatPromptKey).Scan(&val); err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("聊天底座提示词尚未初始化")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"val": val})
}

// handleSetChatPrompt POST /api/chat-prompt — 更新聊天底座提示词。
func handleSetChatPrompt(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	val := arg.Get[string](a, "val")
	dbop.Exec(cf.DB(), "UPDATE config SET val=? WHERE key=?", val, chatPromptKey)
	return handleGetChatPrompt(a, w, r)
}

// handleGetChatPromptDefault GET /api/chat-prompt-default — 读取出厂默认提示词。
func handleGetChatPromptDefault(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"val": assets.ChatPrompt()})
}

func registerChatPrompt() {
	hap.Register(api.New("/api/chat-prompt").WithHandlers(
		handler.GET().WithActions(requireAdmin, handleGetChatPrompt).WithHelp("读取聊天底座提示词"),
		handler.POST().WithParams(
			param.New[string]("val").WithHelp("提示词全文"),
		).WithActions(requireAdmin, handleSetChatPrompt).WithHelp("更新聊天底座提示词"),
	))
	hap.Register(api.New("/api/chat-prompt-default").WithHandlers(
		handler.GET().WithActions(requireAdmin, handleGetChatPromptDefault).WithHelp("读取出厂默认提示词"),
	))
}
