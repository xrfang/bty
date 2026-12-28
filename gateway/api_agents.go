package gateway

import (
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"net/http"
	"sort"
	"sync"
)

// agentListItem 是 /api/agents 返回的单条 agent 摘要，仅含前端列表所需字段，
// 不暴露 password/token/原始 data_port/connected_at。
type agentListItem struct {
	Name     string `json:"name"`
	Redirect string `json:"redirect,omitempty"`
}

// handleAgents 匿名返回在线 agent 清单及跳转地址。
// 本接口匿名暴露在线 agent 名称是产品设计（登录页直接列出节点），
// 不返回任何凭据。登录态由 agent 侧判定：会话无效时 agent 数据面
// 会把浏览器弹回本页（/?agent=名字）展开登录表单。
func handleAgents(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	// 快照在线 agent，避免长时间持锁。
	agentsMu.RLock()
	online := make([]*agentConn, 0, len(agents))
	for _, ac := range agents {
		online = append(online, ac)
	}
	agentsMu.RUnlock()

	if len(online) == 0 {
		return hap.Reply(http.StatusOK).WithData(map[string]any{"agents": []agentListItem{}})
	}

	items := make([]agentListItem, len(online))
	var wg sync.WaitGroup
	for i, ac := range online {
		wg.Go(func() {
			items[i] = agentListItem{Name: ac.name, Redirect: buildDataRedirect(r, ac.dataPort)}
		})
	}
	wg.Wait()
	// map 迭代顺序随机，按名称排序保证列表稳定。
	sort.Slice(items, func(i, j int) bool { return items[i].Name < items[j].Name })
	// 不代表任何 agent 的登录态。
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"agents":    items,
		"logged_in": deviceIdentityOf(r) != nil,
	})
}

func apiAgents() {
	hap.Register(api.New("/api/agents").WithHandlers(
		handler.GET().WithActions(handleAgents).WithHelp("获取在线 agent 列表"),
	))
}
