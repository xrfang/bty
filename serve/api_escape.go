package serve

import (
	"net/http"
	"os"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// escapeSandbox 取该用户的沙箱目录（钥匙私钥只落在那里）。用户查不到时返回空串。
func escapeSandbox(uid uint64) string {
	login := LoginOf(uid)
	if login == "" {
		return ""
	}
	return userHomePath(login)
}

// escapeResidue 判断实态是否留有该用户钥匙的残迹（私钥文件或宿主公钥行）。
// 用于「校验不通过但仍需清理」的场景，避免把半残的钥匙留在盘上。
func escapeResidue(sandboxDir string, uid uint64) bool {
	if _, err := os.Stat(escapeKeyPath(sandboxDir, uid)); err == nil {
		return true
	}
	return escapeAuthHas(escapeComment(uid))
}

// escapeState 以实态为准读用户锁态：三条件（沙箱私钥文件 + ssh config 的 IdentityFile 行 +
// 宿主 authorized_keys 的 comment 行）同时成立才算开；不成立时若探到残留即清干净并回写关态。
// 状态不来自任何事件记录，读出的值恒为校准后的实态。
//
// 返回 (是否开锁, key comment)。
func escapeState(uid uint64) (bool, string) {
	comment := escapeComment(uid)
	sandbox := escapeSandbox(uid)
	if sandbox == "" {
		return false, comment
	}
	if escapeVerify(sandbox, uid) {
		return true, comment
	}
	if escapeResidue(sandbox, uid) {
		if err := escapeLock(cf.DB(), sandbox, uid, "", "invalid"); err != nil {
			chatlog("escape state recalibrate failed", "uid", uid, "err", err.Error())
		}
	}
	return false, comment
}

// escapeStateField 供会话列表 / 元信息 payload 挂载的锁态字段（按会话归属用户的 uid 派生）。
func escapeStateField(uid uint64) string {
	unlocked, _ := escapeState(uid)
	if unlocked {
		return "1"
	}
	return "0"
}

// handleEscapeGet GET /api/escape — 读当前登录用户的沙箱越狱锁状态。
//
// 无会话上下文也可调用（欢迎页等页面直接读实态），每次读取都是一次实态校准。
func handleEscapeGet(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	unlocked, comment := escapeState(uid)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"unlocked":    unlocked,
		"key_comment": comment,
	})
}

// handleEscapePost POST /api/escape — 开 / 关沙箱越狱锁（钥匙按用户唯一，与会话无关）。
//
// action=unlock：为该用户注入 ed25519 钥匙（私钥只落沙箱，宿主仅留公钥）。
// action=lock：清除宿主公钥、沙箱私钥与 ssh config 条目，记 lock(reason='user')。
// session_id 可选，仅用于审计归属；非空时校验会话归属，不通过一律 404。
func handleEscapePost(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "session_id")
	if sid != "" && !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	action := arg.Get[string](a, "action")
	if action != "unlock" && action != "lock" {
		return hap.Reply(http.StatusBadRequest).WithHelp("action 只能是 unlock 或 lock")
	}
	sandbox := escapeSandbox(uid)
	if sandbox == "" {
		return hap.Reply(http.StatusInternalServerError).WithHelp("钥匙操作失败：找不到当前用户的沙箱目录")
	}
	var err error
	if action == "unlock" {
		err = escapeUnlock(cf.DB(), sandbox, uid, sid)
	} else {
		err = escapeLock(cf.DB(), sandbox, uid, sid, "user")
	}
	if err != nil {
		chatlog("escape action failed", "uid", uid, "sid", sid, "action", action, "err", err.Error())
		return hap.Reply(http.StatusInternalServerError).WithHelp("钥匙操作失败：" + err.Error())
	}
	unlocked, comment := escapeState(uid)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"unlocked":    unlocked,
		"key_comment": comment,
	})
}

func registerEscape() {
	hap.Register(api.New("/api/escape").WithHandlers(
		handler.GET().WithActions(requireLogin, handleEscapeGet).WithHelp("沙箱越狱锁：读取当前用户的锁状态"),

		handler.POST().WithParams(
			param.New[string]("action").IsRequired().WithHelp("unlock 或 lock"),
			param.New[string]("session_id").WithHelp("发起操作的会话 ID（可选，仅用于审计）"),
		).WithActions(requireLogin, handleEscapePost).WithHelp("沙箱越狱锁：开锁注入钥匙 / 关锁回收钥匙"),
	))
}
