package serve

import (
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

func handleListNotifications(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"notifications": InboxNotifications(uid),
	})
}

// notifAction 是单条通知操作的通用实现：fn 返回 false 表示通知不存在。
func notifAction(a *arg.Args, fn func(ident string, uid uint64) bool) any {
	uid := arg.GetContext[uint64](a, "uid")
	if !fn(arg.Get[string](a, "ident"), uid) {
		return hap.Reply(http.StatusNotFound).WithHelp("通知不存在")
	}
	return hap.Reply(http.StatusOK)
}

func handleMarkAllNotificationsRead(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	MarkAllNotificationsRead(arg.GetContext[uint64](a, "uid"))
	return hap.Reply(http.StatusOK)
}

func registerNotifications() {
	hap.Register(api.New("/api/notifications").WithHandlers(
		handler.GET().WithActions(requireLogin, handleListNotifications).WithHelp("列出当前用户的收件箱"),
		handler.POST().WithActions(requireLogin, handleMarkAllNotificationsRead).WithHelp("全部已读"),
	))

	hap.Register(api.New("/api/notifications/{ident}/read").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("ident").IsRequired().WithHelp("通知 ident"),
		).WithActions(requireLogin, func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
			return notifAction(a, ReadNotification)
		}).WithHelp("确认一条通知（重要通知降为普通）"),
	))

	hap.Register(api.New("/api/notifications/{ident}/dismiss").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("ident").IsRequired().WithHelp("通知 ident"),
		).WithActions(requireLogin, func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
			return notifAction(a, DismissNotification)
		}).WithHelp("关闭一条通知（重要通知降为普通）"),
	))

	hap.Register(api.New("/api/notifications/{ident}/delete").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("ident").IsRequired().WithHelp("通知 ident"),
		).WithActions(requireLogin, func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
			return notifAction(a, DeleteNotification)
		}).WithHelp("删除一条通知"),
	))
}
