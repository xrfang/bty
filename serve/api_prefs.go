package serve

import (
	"net/http"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// uidCheck 是 uid 可选参数的取值检查器：0 = 全局，正整数 = 用户 id。
var uidCheck = param.ValueBetween(0, 1<<31-1).WithHelp("'uid' 必须为非负整数；0 表示全局配置")

// uidArg 取出可选的 uid 参数并以 int64 返回（缺失或 0 视作全局）。
func uidArg(a *arg.Args) int64 {
	if !a.Has("uid") {
		return 0
	}
	return int64(arg.Get[int](a, "uid"))
}

// prefLogin 取出 uid 参数并映射为 pref 表的 login：0 = 全局行（login=”）。
// admin 即全局：admin 用户的 uid 也归一化到 login=”，不存在 admin 私人 pref。
func prefLogin(a *arg.Args) string {
	uid := uidArg(a)
	if uid == 0 {
		return ""
	}
	return prefScope(LoginOf(uint64(uid)))
}

// handleListPrefs GET /api/prefs - 列出指定用户的偏好（不含 body）。
func handleListPrefs(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return hap.Reply(http.StatusOK).WithData(map[string]any{"prefs": listPrefs(prefLogin(a))})
}

// handleGetPref GET /api/prefs/{name} - 偏好详情（含 content）；本人行优先回落共享池，本人已删除则 404。
func handleGetPref(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	name := arg.Get[string](a, "name")
	if it, _ := getPrefMerged(prefLogin(a), name); it != nil {
		return hap.Reply(http.StatusOK).WithData(it)
	}
	return hap.Reply(http.StatusNotFound).WithHelp("pref %q 不存在", name)
}

// handleSavePref POST /api/prefs - 创建/更新偏好（纯 DB，无文件系统）。
func handleSavePref(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	name := strings.TrimSpace(arg.Get[string](a, "name"))
	desc := strings.TrimSpace(arg.Get[string](a, "description"))
	content := arg.Get[string](a, "content")
	login := prefLogin(a)
	if err := savePref(login, name, desc, content); err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	return hap.Reply(http.StatusOK).WithData(getPref(login, name))
}

// handleDeletePref DELETE /api/prefs/{name} - 删除偏好（对用户即彻底删除）。
func handleDeletePref(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := prefLogin(a)
	name := arg.Get[string](a, "name")
	if it, _ := getPrefMerged(login, name); it == nil {
		return hap.Reply(http.StatusNotFound).WithHelp("pref %q 不存在", name)
	}
	if err := deletePref(login, name); err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	return hap.Reply(http.StatusOK)
}

func registerPrefs() {
	hap.Register(api.New("/api/prefs").WithHandlers(
		handler.GET().WithParams(
			param.New[int]("uid").WithCheckers(uidCheck).WithHelp("用户 id；0 = 全局行"),
		).WithActions(requireSelfOrAdmin, handleListPrefs).WithHelp("列出指定用户的偏好"),

		handler.POST().WithParams(
			param.New[int]("uid").WithCheckers(uidCheck).WithHelp("用户 id；0 = 全局行"),
			param.New[string]("name").IsRequired().WithHelp("偏好名称（kebab-case）"),
			param.New[string]("description").WithHelp("一句话描述"),
			param.New[string]("content").WithHelp("偏好正文"),
		).WithActions(requireSelfOrAdmin, handleSavePref).WithHelp("创建/更新偏好"),
	))

	hap.Register(api.New("/api/prefs/{name}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("name").IsRequired().WithHelp("偏好名称"),
			param.New[int]("uid").WithCheckers(uidCheck).WithHelp("用户 id；0 = 全局行"),
		).WithActions(requireSelfOrAdmin, handleGetPref).WithHelp("获取偏好详情"),

		handler.DELETE().WithParams(
			param.New[string]("name").IsRequired().WithHelp("偏好名称"),
			param.New[int]("uid").WithCheckers(uidCheck).WithHelp("用户 id；0 = 全局行"),
		).WithActions(requireSelfOrAdmin, handleDeletePref).WithHelp("删除偏好"),
	))
}
