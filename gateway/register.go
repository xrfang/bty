package gateway

import (
	"database/sql"

	"go.xrfang.cn/hap/v2/api"
)

// register 注册所有 Gateway HTTP/WS 路由。
// 调用方必须保证 db 在整个服务生命周期内有效。
//
// /conn 与 /api/* 共用 http.DefaultServeMux（hap 不传 mx 参数时默认行为）。
// /conn 用 hap 注册（与 serve/api_chat.go 的 /ws 一致）：handler 内部
// 自行用 http.Error 或 websocket.Accept 接管 w/r，返回 nil 让 hap 收手。
func register(db *sql.DB, workDir string) {
	// 控制面 JSON/urlencoded body 上限 1MB：登录/注册等端点正常 body 仅几百字节，
	// 防超大 body 打内存。multipart 不受此限制（hap 内部已有独立内存上限）。
	api.SetMaxBodyBytes(1 << 20)
	apiAgents()
	apiCheck()
	apiOTP()
	apiAdminLogin()
	apiAdminAgents(db)
	apiAgentUpdates(db)
	apiAdminArtifacts(db, workDir)
	apiOTPSync(db)
	apiSelect()
	apiChatroom()
	apiChat()
	apiAdminSchema()
	registerVersion()

	apiRegister(db)
	apiLogout()
	apiConn(db)
	registerGatewayPage()
}
