package serve

import (
	"net/http"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// selfAgentName 是本 agent 自己的名字（从 config 表 agent.name 读取）。
// 空字符串表示本 agent 未注册到 gateway。
var selfAgentName string

// unauthorized 给未授权响应附上 X-Bty-Agent 头标识来源 agent。
// gateway 数据面是纯字节转发，无法替 agent 加头，故由 agent 自行标注，
// 前端据此跳转对应 agent 的登录入口。直连访问不加该头。
func unauthorized(w http.ResponseWriter, r *http.Request) {
	if selfAgentName != "" && viaGateway(r) {
		w.Header().Set("X-Bty-Agent", selfAgentName)
	}
}

// currentUserID 取当前请求的 uid：来自 device 中间件写入的 request context。
// 未登录（无有效 device cookie）时 panic 401。
func currentUserID(w http.ResponseWriter, r *http.Request) uint64 {
	uid := uidFromRequest(r)
	if uid == 0 {
		unauthorized(w, r)
		panic(hap.Reply(http.StatusUnauthorized).WithHelp("未登录"))
	}
	return uid
}
func requireAdmin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserID(w, r)
	u := getUserByID(uid)
	if u == nil || !u.Bool("admin") {
		return hap.Reply(http.StatusForbidden).WithHelp("需要管理员权限")
	}
	return a.WithContext("uid", uid)
}

// requireSelfOrAdmin 用于 profiles / prompts 这一类「既给 admin 操作全局，
// 也允许非 admin 操作自己」的资源。规则：
//   - admin 放行；
//   - 非 admin 只能操作 uid=自己：传 0 等同于传自己；显式传其它 uid 一律 403。
//
// uid 可能来自 query（GET/DELETE）也可能来自 body（POST），这里统一在 args
// 容器中改写，下游 handler 看到的 uid 始终是非 admin 的 caller uid。
func requireSelfOrAdmin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserID(w, r)
	u := getUserByID(uid)
	if u == nil {
		unauthorized(w, r)
		return hap.Reply(http.StatusUnauthorized).WithHelp("未登录")
	}
	if u.Bool("admin") {
		return a.WithContext("uid", uid)
	}
	target := uidArg(a)
	if target != 0 && uint64(target) != uid {
		return hap.Reply(http.StatusForbidden).WithHelp("只能操作自己的配置")
	}
	a.Set("uid", int(uid))
	return a.WithContext("uid", uid)
}

func getUserByID(id uint64) dbop.Record {
	return dbop.QueryRow(cf.DB(), `SELECT * FROM users WHERE id=?`, id)
}

// isAdminLogin 判断 login 对应的用户是否 admin；用户不存在按非 admin 处理。
// 供工具侧（无 HTTP request 上下文）做与 requireAdmin 同权的判断。
func isAdminLogin(login string) bool {
	u := dbop.QueryRow(cf.DB(), `SELECT admin FROM users WHERE login=?`, login)
	return u != nil && u.Bool("admin")
}

// requireSkillWrite 校验 skill 写权限：项目分区（scope 非空）登录即可，
// 全局分区（scope 缺省）仅 admin。与 skill_manage 工具的分区规则同权。
func requireSkillWrite(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserID(w, r)
	scope, bad := resolveScope(a)
	if bad != nil {
		return bad
	}
	if scope == "" {
		u := getUserByID(uid)
		if u == nil || !u.Bool("admin") {
			return hap.Reply(http.StatusForbidden).WithHelp("全局 skill 需要管理员权限")
		}
	}
	return a.WithContext("uid", uid)
}

// requireLogin 取当前请求的 uid：来自 device 中间件写入的 request context。
func requireLogin(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return a.WithContext("uid", currentUserID(w, r))
}
