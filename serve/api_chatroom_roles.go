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

// —— HTTP API ——

// chatRoleInputFromArgs 从请求参数读取表单字段。
func chatRoleInputFromArgs(a *arg.Args) chatRoleInput {
	return chatRoleInput{
		Nickname:    arg.Get[string](a, "nickname"),
		Description: arg.Get[string](a, "description"),
		ModelVendor: arg.Get[string](a, "model_vendor"),
		ModelName:   arg.Get[string](a, "model_name"),
		Temperature: arg.Get[float64](a, "temperature"),
		Reasoning:   arg.Get[string](a, "reasoning"),
		Prompt:      arg.Get[string](a, "prompt"),
	}
}

// chatRoleErrReply 把角色操作错误映射为 HTTP 响应。
func chatRoleErrReply(err error) any {
	switch {
	case errors.Is(err, errChatRoleNotFound):
		return hap.Reply(http.StatusNotFound).WithHelp("%s", err.Error())
	case errors.Is(err, errChatRoleForbidden):
		return hap.Reply(http.StatusForbidden).WithHelp("%s", err.Error())
	default:
		return hap.Reply(http.StatusBadRequest).WithHelp("%s", err.Error())
	}
}

func handleListChatRoles(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	roles := listChatRoles(uid, currentUserIsAdmin(a))
	return hap.Reply(http.StatusOK).WithData(map[string]any{"roles": roles})
}

func handleGetChatRole(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	role, ok := getChatRole(uid, currentUserIsAdmin(a), arg.Get[string](a, "id"))
	if !ok {
		return hap.Reply(http.StatusNotFound).WithHelp("角色不存在")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"role": role})
}

func handleCreateChatRole(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	role, err := createChatRole(uid, currentUserIsAdmin(a), chatRoleInputFromArgs(a))
	if err != nil {
		return chatRoleErrReply(err)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"role": role})
}

func handleUpdateChatRole(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	role, err := updateChatRole(uid, currentUserIsAdmin(a), arg.Get[string](a, "id"), chatRoleInputFromArgs(a))
	if err != nil {
		return chatRoleErrReply(err)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"role": role})
}

func handleSetChatRoleEnabled(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	if err := setChatRoleEnabled(uid, arg.Get[string](a, "id"), arg.Get[bool](a, "enabled")); err != nil {
		return chatRoleErrReply(err)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

func handleDeleteChatRole(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := currentUserUID(a)
	if err := deleteChatRole(uid, arg.Get[string](a, "id")); err != nil {
		return chatRoleErrReply(err)
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

// registerChatroomRoles 注册聊天室角色 CRUD 路由。
func registerChatroomRoles() {
	roleParams := func() []param.Param {
		return []param.Param{
			param.New[string]("nickname").IsRequired().WithHelp("角色昵称"),
			param.New[string]("description").WithHelp("一句话描述"),
			param.New[string]("model_vendor").IsRequired().WithHelp("模型供应商名"),
			param.New[string]("model_name").IsRequired().WithHelp("模型名"),
			param.New[float64]("temperature").IsRequired().WithHelp("采样温度"),
			param.New[string]("reasoning").IsRequired().WithHelp("推理档位"),
			param.New[string]("prompt").WithHelp("系统提示词"),
		}
	}
	hap.Register(api.New("/api/chatroom-roles").WithHandlers(
		handler.GET().WithActions(requireLogin, handleListChatRoles).WithHelp("列出聊天室角色"),
		handler.POST().WithParams(roleParams()...).
			WithActions(requireLogin, handleCreateChatRole).WithHelp("新建聊天室角色"),
	))
	hap.Register(api.New("/api/chatroom-roles/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("id").IsRequired().WithHelp("角色 ID"),
		).WithActions(requireLogin, handleGetChatRole).WithHelp("聊天室角色详情"),
		handler.DELETE().WithParams(
			param.New[string]("id").IsRequired().WithHelp("角色 ID"),
		).WithActions(requireLogin, handleDeleteChatRole).WithHelp("删除聊天室角色"),
	))
	hap.Register(api.New("/api/chatroom-roles/{id}/update").WithHandlers(
		handler.POST().WithParams(append([]param.Param{
			param.New[string]("id").IsRequired().WithHelp("角色 ID"),
		}, roleParams()...)...).
			WithActions(requireLogin, handleUpdateChatRole).WithHelp("更新聊天室角色"),
	))
	hap.Register(api.New("/api/chatroom-roles/{id}/enabled").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("id").IsRequired().WithHelp("角色 ID"),
			param.New[bool]("enabled").IsRequired().WithHelp("true 启用 / false 停用"),
		).WithActions(requireLogin, handleSetChatRoleEnabled).WithHelp("启用/停用聊天室角色"),
	))
}
