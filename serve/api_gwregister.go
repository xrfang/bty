package serve

import (
	"database/sql"
	"net/http"
	"strings"

	"bty/internal/regclient"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// saveAgentConfig 写入 agent 注册相关的 config 行。
func saveAgentConfig(db *sql.DB, key, val string) {
	dbop.Exec(db, `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, key, val)
}

// handleGwRegister 处理 /api/gwregister：凭管理端签发的注册码把本 agent
// 注册到 gateway。握手目标与落库地址均取自注册码内嵌的权威地址；
// 落库后踢掉旧连接，gatewayLoop 随即用新地址与新 key 重连。
func handleGwRegister(a *arg.Args, _ http.ResponseWriter, _ *http.Request) any {
	regCode := strings.TrimSpace(arg.Get[string](a, "reg_code"))
	if regCode == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("reg_code 不能为空")
	}
	name, apiKey, authURL, err := regclient.Register(regCode)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp(err.Error())
	}
	db := cf.DB()
	saveAgentConfig(db, "agent.reg_url", authURL)
	saveAgentConfig(db, "agent.name", name)
	saveAgentConfig(db, "agent.reg_key", apiKey)
	// 清掉上一轮遗留的失败信息（如旧 key 导致的 401），前端立即切到"连接中…"
	setGwStatus(false, authURL, "")
	// 旧连接仍指向旧 gateway，踢掉后 gatewayLoop 才会用新地址/新 key 重连
	kickGateway()
	selfAgentName = name
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"name":        name,
		"gateway_url": authURL,
	})
}

func registerGwRegister() {
	hap.Register(api.New("/api/gwregister").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("reg_code").IsRequired().WithHelp("管理端签发的注册码"),
		).WithActions(handleGwRegister).WithHelp("凭注册码把本 agent 注册到 gateway"),
	))
}
