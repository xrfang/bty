package serve

import (
	"slices"
	"sync"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/sandbox"
)

// sessionPermHandle 是一个活跃回合的权限运行态句柄：本回合的 fs 工具 guard 与
// 沙箱配置都挂在它上面，写权限变更时按它就地热更新。
type sessionPermHandle struct {
	g   *tools.Guard
	cfg *sandbox.Config
	// 上次下发给 guard 的集合，用于算差集（guard 不暴露自身内容）
	grw, gro []string
}

// sessionPerms 是 sid → 活跃回合句柄的注册表；无活跃回合的 sid 不在表中。
// 互斥锁同时串行化热更新：句柄的 grw/gro 是读-改-写，并发 apply 会互相覆盖。
var (
	sessionPermsMu sync.Mutex
	sessionPerms   = map[string]*sessionPermHandle{}
)

// sessionPermHandleOf 取某 sid 当前的活跃回合句柄。
func sessionPermHandleOf(sid string) (*sessionPermHandle, bool) {
	sessionPermsMu.Lock()
	defer sessionPermsMu.Unlock()
	h, ok := sessionPerms[sid]
	return h, ok
}

// registerSessionPerms 登记本回合句柄（同 sid 新回合覆盖旧值）。
func registerSessionPerms(sid string, h *sessionPermHandle) {
	sessionPermsMu.Lock()
	defer sessionPermsMu.Unlock()
	if h == nil {
		delete(sessionPerms, sid)
		return
	}
	sessionPerms[sid] = h
}

// clearSessionPerms 回合结束时注销句柄，避免权限热更新作用到已回收的运行态。
func clearSessionPerms(sid string) {
	sessionPermsMu.Lock()
	defer sessionPermsMu.Unlock()
	delete(sessionPerms, sid)
}

// applySessionPathPerms 按 sid 从 DB 重算权限集合并就地热更新本回合的 guard 与
// 沙箱配置，使写权限开关立即生效；该 sid 当前无活跃回合时 no-op。
func applySessionPathPerms(sid string) {
	sessionPermsMu.Lock()
	defer sessionPermsMu.Unlock()
	h, ok := sessionPerms[sid]
	if !ok {
		return
	}
	paths := loadSessionPaths(cf.DB(), sessionOwner(sid), sid)
	// 先删掉不再授权的（Del 同时清 rw/ro，故先删后加，支持只读↔可写改向）
	for _, p := range h.grw {
		if !slices.Contains(paths.RW, p) {
			h.g.Del(p)
		}
	}
	for _, p := range h.gro {
		if !slices.Contains(paths.RO, p) {
			h.g.Del(p)
		}
	}
	if err := h.g.AddRW(paths.RW...); err != nil {
		chatlog("session perms: guard AddRW failed", "sid", sid, "err", err.Error())
	}
	if err := h.g.AddRO(paths.RO...); err != nil {
		chatlog("session perms: guard AddRO failed", "sid", sid, "err", err.Error())
	}
	h.grw, h.gro = paths.RW, paths.RO
	// 沙箱 cfg 整表替换：与 guard 同源重算，避免两套判定漂移
	rwx, rox, ro := sandboxPathSets(paths, sandboxRoPaths(cf.DB())...)
	h.cfg.RwxPaths.Set(rwx...)
	h.cfg.RoxPaths.Set(rox...)
	h.cfg.RoPaths.Set(ro...)
	if paths.Home != "" {
		h.cfg.WorkDir = paths.Home
	}
}
