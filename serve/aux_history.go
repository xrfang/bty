package serve

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"

	"bty/internal"
)

// sessionLocks 按 sid 保存进程内互斥锁：同一会话的 jsonl/idx 必须串行追加，否则偏移竞争。
var sessionLocks sync.Map

// lockSession 锁住 sid 对应的会话历史，返回解锁闭包。
func lockSession(sid string) func() {
	v, _ := sessionLocks.LoadOrStore(sid, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock
}

// historySession 是 SDK history.Folder 的 bty 侧薄封装，为 "sidecar idx 损坏" 提供自愈。
//
// 背景：会话历史存于 <workDir>/users/<login>/<sid>/history.jsonl，旁挂 sidecar
// history.idx（每行 "offset,role"）。读取时按 idx 里的字节偏移切片 jsonl 再
// json.Unmarshal；一旦偏移错位、切片跨了两条消息，就会报
// "invalid character '{' after top-level value"（偏移偏小则切片为空 →
// "unexpected end of JSON input"）。
//
// SDK 的 validateIdx 只比对 idx 与 jsonl 的行数、不校验偏移，因此"行数恰好相等"
// 的坏 idx 能长期存活；且 Bind 只在缓存未命中时才校验——同一个 Folder 实例读出
// 错误后缓存里已是坏条目，再 Bind 也走缓存命中、不会自愈。
//
// 自愈手段：删掉 idx，用**新的** history.Folder 实例重新 Bind——新实例缓存必为空，
// 行数不一致就会触发 SDK 的 rebuildIdx 重建全部偏移。只自愈一次，避免 jsonl 自身
// 真损坏时反复重读。
type historySession struct {
	history.Manager // 已 Bind 的 Folder，未覆盖的方法直接透传
	uid             uint64
	sid             string
	healed          bool // 是否已自愈过（每实例最多一次）
}

// newHistorySession 打开并绑定 uid 名下的 sid 会话历史；Bind 可能追加 meta，全程持锁。
func newHistorySession(uid uint64, sid string) (*historySession, error) {
	defer lockSession(sid)()
	return newHistorySessionLocked(uid, sid)
}

// newHistorySessionLocked 是已持会话锁时的绑定实现，供 setSessionMeta 复用。
func newHistorySessionLocked(uid uint64, sid string) (*historySession, error) {
	h := &historySession{uid: uid, sid: sid}
	f, err := h.bind()
	if err != nil {
		if h.rebind() != nil {
			return nil, err
		}
		if f, err = h.bind(); err != nil {
			return nil, err
		}
	}
	h.Manager = f
	return h, nil
}

// sessionMeta 返回会话应声明的全部 meta 属性。
// version 一并声明：SetMeta 整体替换声明，漏掉它会被 syncMeta 当成删除。
// name=用户名（非 user_id）；proj=session_paths 中 is_home=1 的 path；title=会话标题。
// proj/title 空值按 SetMeta 语义「保持现状」：既不写入也不删除，避免污染旧 meta。
// bind 与 setSessionMeta 共用它，保证每次 Bind 声明一致，不会互相把对方的属性 diff 掉。
func sessionMeta(uid uint64, sid string) map[string]string {
	meta := map[string]string{
		"version": internal.Version(),
		"name":    LoginOf(uid),
		"proj":    "",
		"title":   sessionTitle(sid),
	}
	if rec := dbop.QueryRow(cf.DB(),
		`SELECT path FROM session_paths WHERE session_id=? AND is_home=1 LIMIT 1`, sid); rec != nil {
		meta["proj"] = rec.Str("path")
	}
	return meta
}

// setSessionMeta 刷新 sid 会话 history.jsonl 的 name/proj meta 属性，作为工作目录
// 设置/切换等写入点的明确入口。全程持锁，避免与同会话消息追加竞争 idx 偏移。
func setSessionMeta(uid uint64, sid string) error {
	defer lockSession(sid)()
	hs, err := newHistorySessionLocked(uid, sid)
	if err != nil {
		return err
	}
	hs.SetMeta(sessionMeta(uid, sid))
	return hs.Manager.Bind("users", LoginOf(uid), sid, "history")
}

// newBoundHistory 返回带自愈与会话写锁的 historySession。
// runChat 等路径把它交给 SDK，使 Emit 内部的 Append/Load 也走同一把锁与自愈。
func newBoundHistory(uid uint64, sid string) (*historySession, error) {
	h, err := newHistorySession(uid, sid)
	if err != nil {
		return nil, err
	}
	return h, nil
}

// bind 用新的 Folder 实例绑定会话历史；内部调用方已持会话锁。
func (h *historySession) bind() (history.Manager, error) {
	f, err := history.Folder(workDir)
	if err != nil {
		return nil, err
	}
	f.SetMeta(sessionMeta(h.uid, h.sid))
	if err := f.Bind("users", LoginOf(h.uid), h.sid, "history"); err != nil {
		return nil, err
	}
	return f, nil
}

// idxPath 返回 sidecar idx 路径。
func (h *historySession) idxPath() string {
	return filepath.Join(SessionDir(LoginOf(h.uid), h.sid), "history.idx")
}

// rebind 自愈：删除损坏的 sidecar idx（含 SDK Replace 可能残留的 .tmp），
// 换新 Folder 实例重绑（触发 SDK rebuildIdx 重建偏移）。每个实例只执行一次；
// 已自愈过再调用返回错误，调用方据此放弃重试、如实上报。
func (h *historySession) rebind() error {
	if h.healed {
		return errors.New("history: 已自愈过一次，放弃重复重试")
	}
	h.healed = true
	for _, p := range []string{h.idxPath(), h.idxPath() + ".tmp"} {
		if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	f, err := h.bind()
	if err != nil {
		return err
	}
	h.Manager = f
	return nil
}

// reheal 供 runChat 在 Emit 报索引错误后强制再自愈一次：忽略每实例只自愈一次的限制，
// 删 idx 重建并把新 Manager 换到本实例上。SDK client 持有的是本实例（经 metaHistory
// 嵌入），换 Manager 后下一次读取即走重建后的索引，无需重建 client。
func (h *historySession) reheal() error {
	defer lockSession(h.sid)()
	h.healed = false
	return h.rebind()
}

// Bind 绑定会话历史；写锁保证与同会话其他写入串行。
func (h *historySession) Bind(path ...string) error {
	defer lockSession(h.sid)()
	return h.Manager.Bind(path...)
}

// Append 追加消息；写锁保证 jsonl 与 idx 的偏移计算不被并发写破坏。
func (h *historySession) Append(msgs ...openai.Message) error {
	defer lockSession(h.sid)()
	return h.appendLocked(msgs...)
}

// appendLocked 是已持会话锁时的追加实现，供 metaHistory 保证基数与落盘原子。
func (h *historySession) appendLocked(msgs ...openai.Message) error {
	return h.Manager.Append(msgs...)
}

// Replace 替换历史；与 Append 共用同一把会话写锁。
func (h *historySession) Replace(msgs ...openai.Message) error {
	defer lockSession(h.sid)()
	return h.Manager.Replace(msgs...)
}

// Load 读取全量历史；失败时持锁自愈并重试一次。
func (h *historySession) Load() (msgs []openai.Message, err error) {
	msgs, err = h.Manager.Load()
	if err != nil {
		defer lockSession(h.sid)()
		if h.rebind() == nil {
			msgs, err = h.Manager.Load()
		}
	}
	return
}

// Range 读取一段历史；失败时持锁自愈并重试一次。
func (h *historySession) Range(off, n int) (msgs []openai.Message, err error) {
	msgs, err = h.Manager.Range(off, n)
	if err != nil {
		defer lockSession(h.sid)()
		if h.rebind() == nil {
			msgs, err = h.Manager.Range(off, n)
		}
	}
	return
}

// Count 返回 raw 条目数；失败时持锁自愈并重试一次。
func (h *historySession) Count() (n int, err error) {
	n, err = h.Manager.Count()
	if err != nil {
		defer lockSession(h.sid)()
		if h.rebind() == nil {
			n, err = h.Manager.Count()
		}
	}
	return
}

// List 返回 idx 条目（消息导航用）。SDK 的 List 不返回 error——idx 解析失败时
// 它会静默给出空列表；Bind 阶段已做过一致性校验，这里直接透传。
func (h *historySession) List(role ...string) []history.IdxEntry {
	return h.Manager.List(role...)
}

// historyError 是 history 读取失败的统一 500 响应。
// 错误详情随 help 文案回传，便于前端/用户判断是"临时坏索引"还是"文件真损坏"。
func historyError(err error) any {
	return hap.Reply(http.StatusInternalServerError).
		WithHelp("读取会话历史失败（已尝试重建历史索引）：%v", err)
}
