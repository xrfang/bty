package gateway

import (
	"context"
	"net/http"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleCheck 点击"进入"时的会话预检：向对应 agent 发 session_check，
// 校验浏览器的 agent 侧 device cookie 是否仍有效。
// 有效则返回数据面跳转地址（前端直接跳转，一步进入）；
// 无效或通信失败返回 valid=false（前端原地展开登录表单，避免
// "跳过去再被弹回"的往返）。
func handleCheck(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	agentName := arg.Get[string](a, "agent_name")

	agentsMu.RLock()
	ac := agents[agentName]
	agentsMu.RUnlock()
	if ac == nil {
		return hap.Reply(http.StatusOK).WithData(map[string]any{"valid": false})
	}

	// 浏览器携带的该 agent 侧 device cookie（名为 device_<agent名>，与 gateway 自己的 gw_device 不同名）。
	uuid := ""
	if c, err := r.Cookie(agentDeviceCookieName(agentName)); err == nil {
		uuid = c.Value
	}
	if uuid == "" {
		return hap.Reply(http.StatusOK).WithData(map[string]any{"valid": false})
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	valid, err := ac.sendSessionCheck(ctx, uuid)
	if err != nil || !valid {
		return hap.Reply(http.StatusOK).WithData(map[string]any{"valid": false})
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"valid":    true,
		"redirect": buildDataRedirect(r, ac.dataPort),
	})
}

func apiCheck() {
	hap.Register(api.New("/api/check").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("agent_name").IsRequired().WithHelp("agent 名称"),
		).WithActions(handleCheck).WithHelp("校验浏览器在指定 agent 上的会话有效性"),
	))
}
