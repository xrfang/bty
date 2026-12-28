package serve

import (
	"errors"
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// handleGetHealth GET /api/system/health — 返回 prepare 自检报告（与 CLI --json 同结构）。
//
// 默认读进程内缓存（本进程首次访问才真正探测）；?refresh=1 强制重探。
// 探测可能耗时数秒（boundary 要 fork 沙箱、browser 要跑冒烟），故不在每次 GET 里重跑。
func handleGetHealth(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	refresh := r.URL.Query().Get("refresh") == "1"
	return hap.Reply(http.StatusOK).WithData(cachedPrepReport(r.Context(), refresh))
}

// handleFixHealth POST /api/system/health/fix — 按 key 执行单项修复，返回修复后的最新报告。
//
// 错误码：400 未知步骤 / 该项不支持自动修复；500 修复动作本身失败。
// 注意 browser 的修复要下载 ~400MB Chromium，可能持续数分钟，客户端不得设短超时。
func handleFixHealth(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	rep, err := fixPrepStep(r.Context(), arg.Get[string](a, "key"))
	switch {
	case errors.Is(err, errUnknownPrepStep):
		return hap.Reply(http.StatusBadRequest).WithHelp("未知步骤")
	case errors.Is(err, errPrepNotFixable):
		return hap.Reply(http.StatusBadRequest).WithHelp("该步骤不支持自动修复")
	case err != nil:
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}
	return hap.Reply(http.StatusOK).WithData(rep)
}

func registerHealth() {
	hap.Register(api.New("/api/system/health").WithHandlers(
		handler.GET().WithActions(requireLogin, handleGetHealth).WithHelp("系统自检报告（对应 bty prepare --json）"),
	))

	hap.Register(api.New("/api/system/health/fix").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("key").IsRequired().WithHelp("要修复的自检项 key"),
		).WithActions(requireAdmin, handleFixHealth).WithHelp("按项执行系统自检修复"),
	))
}
