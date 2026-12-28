package serve

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"time"

	"uuid"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// defaultSessionTitle 是新建 session 的默认标题（占位，随后被异步标题生成替换）。
const defaultSessionTitle = "新会话"

// writeUnread 把 session 的 unread 字段直写为 n。sidebar 据此区分"异常未读"与"正常未读"：
//
//	n == 0          → 已读（用户 watch 时）
//	n 为奇数（目前用 1）→ chat 异常终止（粉红）
//	n 为偶数（目前用 2）→ chat 正常结束（浅绿）
//
// 走 sessionManager 只能固定写 1，所以这里用直写——unread 的写入与 title 无关，无串行化冲突。
// 用 db.Exec 而非 dbop.Exec：后者失败会 panic，会被 chat-finished 的 act.Catch 捕获、
// 进而吞掉后续的 EmitMeta，前端收不到 unread 更新。db.Exec 返回 error，调用方自行处理。
func writeUnread(sid string, n int) error {
	_, err := cf.DB().Exec(`UPDATE sessions SET unread=? WHERE id=?`, n, sid)
	return err
}

// SessionPath 返回 "<workDir>/users/<login>/<session_id>/history.jsonl"。
// session_id 是 sessions 表的主键（UUID v7 字符串）。
func SessionPath(login string, sid string) string {
	return filepath.Join(SessionDir(login, sid), "history.jsonl")
}

// SessionDir 返回 session 容器目录 "<workDir>/users/<login>/<session_id>/"。
// workDir 是 botany 服务启动时 --workdir 指定的全局数据根。
func SessionDir(login string, sid string) string {
	return filepath.Join(userDataDir(login), sid)
}

// ========== session 串行写入（goroutine + chan）==========

type (
	sessionRep struct {
		sid string
		err error
	}
	sessionReq struct {
		uid   uint64
		sid   string
		title string
		// origin 仅建会话时生效（空串 = 用户会话；'scheduled' = 定时任务执行会话）。
		// 改名/unread 分支不读写该列。
		origin string
		reply  chan sessionRep
	}
)

func updateSession(uid uint64, sid string, title string) (string, error) {
	return updateSessionWithOrigin(uid, sid, title, "")
}

// updateSessionWithOrigin 同 updateSession，但可指定新建会话的 origin（侧栏据此过滤，
// 定时任务执行会话写 'scheduled'）。sid 非空（改名 / 清 unread）时 origin 被忽略。
func updateSessionWithOrigin(uid uint64, sid string, title string, origin string) (string, error) {
	ech := make(chan sessionRep)
	req := sessionReq{uid: uid, sid: sid, title: title, origin: origin, reply: ech}
	sessionManager <- req
	sr := <-ech
	return sr.sid, sr.err
}

// tryUpdateSession 与 updateSession 相同，但带 5 秒超时。
// 用于 runChat defer 等不能阻塞的关键路径：超时只记日志，不阻塞 chat 收尾。
func tryUpdateSession(uid uint64, sid string, title string) (string, error) {
	ech := make(chan sessionRep)
	req := sessionReq{uid: uid, sid: sid, title: title, reply: ech}
	select {
	case sessionManager <- req:
		sr := <-ech
		return sr.sid, sr.err
	case <-time.After(5 * time.Second):
		return sid, fmt.Errorf("session update timeout")
	}
}

var sessionManager chan sessionReq

func init() {
	sessionManager = make(chan sessionReq)
	go func() {
		for sc := range sessionManager {
			func() {
				defer act.Catch(func(err error) error {
					sc.reply <- sessionRep{sid: sc.sid, err: err}
					return err
				})
				var cmd string
				var arg []any // 每次循环重置（修复：必须在 func 内，不能在 for 外累积）
				if sc.uid == 0 {
					cmd = `UPDATE sessions SET `
					// uid==0 一律是改名（maybeUpdateTitle / 手动重命名）= 用户活动，bump updated。
					cmd += `title=?,updated=?`
					arg = append(arg, sc.title, time.Now().Unix())
					cmd += ` WHERE id=?`
					arg = append(arg, sc.sid)
				} else if sc.sid == "" {
					u := uuid.NewV7()
					sc.sid = u.String()
					cmd = `INSERT INTO sessions (id,user_id,title,origin) VALUES (?,?,?,?)`
					arg = append(arg, sc.sid, sc.uid, sc.title, sc.origin)
				} else {
					// watch 进来清 unread：仅字段状态变更，不动 updated。
					// 原 init/schema/sessions.sql 的 AFTER UPDATE 触发器会误把"点开看一眼"
					// 也顶到 sidebar 最上——已移除触发器，这里只写 unread=0。
					cmd = `UPDATE sessions SET unread=0 WHERE id=?`
					arg = append(arg, sc.sid)
				}
				dbop.Exec(cf.DB(), cmd, arg...)
			}()
		}
	}()
}

// ========== session cancel 注册表 ==========

// 每个 session 的 cancel 函数注册表。
//
// runChat 启动时 Register，chat 结束时 Unregister，
// 前端发 cancel 消息时 Cancel。
// cancelEntry 记录 cancel 函数及其注册序号；Unregister 用序号做条件删除。
type cancelEntry struct {
	id           uint64
	cancel       context.CancelFunc
	userCanceled bool // 用户点停止时为 true；调度器/系统取消保持 false
}

var (
	cancelsMu sync.RWMutex
	cancelSeq uint64
	cancels   = make(map[string]cancelEntry)
)

// Register 注册（或替换）session 的 cancel 函数，返回本次注册的序号。
// 已有 cancel 时先调旧的（防御性，正常情况不会）。
func Register(sid string, cancel context.CancelFunc) uint64 {
	cancelsMu.Lock()
	defer cancelsMu.Unlock()
	if old, ok := cancels[sid]; ok {
		old.cancel()
	}
	cancelSeq++
	cancels[sid] = cancelEntry{id: cancelSeq, cancel: cancel}
	return cancelSeq
}

// Unregister 仅在 sid 当前注册者仍是本次注册的 cancel 时移除。
// 条件删除：插嘴"结束旧一轮、启动新一轮"时，旧一轮的 Unregister
// 不得误删新一轮已注册的 cancel（否则新一轮失去 cancel/active 能力）。
func Unregister(sid string, id uint64) {
	cancelsMu.Lock()
	defer cancelsMu.Unlock()
	if cur, ok := cancels[sid]; ok && cur.id == id {
		delete(cancels, sid)
	}
}

// Cancel 调 session 的 cancel 函数（系统/调度器取消，不标记用户主动停止）。
func Cancel(sid string) bool {
	cancelsMu.RLock()
	cancel, ok := cancels[sid]
	cancelsMu.RUnlock()
	if ok {
		cancel.cancel()
	}
	return ok
}

// CancelByUser 标记用户主动停止后再取消 context。
// 标记仅用于日志归因，不参与控制流；本地 ctx 取消均不重试。
func CancelByUser(sid string) bool {
	cancelsMu.Lock()
	entry, ok := cancels[sid]
	if ok {
		entry.userCanceled = true
		cancels[sid] = entry
	}
	cancelsMu.Unlock()
	if ok {
		entry.cancel()
	}
	return ok
}

// IsUserCanceled 返回指定注册轮次是否被用户主动停止，仅用于可观测性。
func IsUserCanceled(sid string, id uint64) bool {
	cancelsMu.RLock()
	defer cancelsMu.RUnlock()
	entry, ok := cancels[sid]
	return ok && entry.id == id && entry.userCanceled
}

// IsActive returns whether there is an in-flight runChat for this sid.
//
// 调用方约束：传入的 sid 必须是调用者自己有权限的（业务层负责校验归属）。
// 返回 true 的 sid 必须在 runChat 启动期间才有效，runChat 退出（defer
// Unregister）后立即翻 false，行为可观测。
//
// 用法：/api/sessions 列表的 streaming 字段，让重载前端在 /api/sessions
// 完成后能立刻恢复 sidebar 红边条 + send 停止按钮。
func IsActive(sid string) bool {
	cancelsMu.RLock()
	_, ok := cancels[sid]
	cancelsMu.RUnlock()
	return ok
}

// ========== 立即重试信号 ==========

var (
	retryNowMu sync.Mutex
	retryNow   = map[string]chan struct{}{}
)

func registerRetryNow(sid string) chan struct{} {
	ch := make(chan struct{}, 1)
	retryNowMu.Lock()
	retryNow[sid] = ch
	retryNowMu.Unlock()
	return ch
}

func unregisterRetryNow(sid string) {
	retryNowMu.Lock()
	delete(retryNow, sid)
	retryNowMu.Unlock()
}

func signalRetryNow(sid string) {
	retryNowMu.Lock()
	ch := retryNow[sid]
	retryNowMu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// ========== 插嘴 pending 队列 ==========

// pendingMsg 一条插嘴消息（LLM 输出中用户发送，暂存待注入 / 新一轮消费）。
type pendingMsg struct {
	// id 由前端生成（插嘴 send 时携带），用于取消排队中的插嘴（RemovePending）。
	id      string
	content string
	vendor  string
	model   string
	refs    []drawerItem
	// params 该条插嘴携带的本轮参数（send 分支已解析成会话有效值）；
	// 消费点 1（本轮注入）忽略它，消费点 2（合并开新一轮）用该批最后一条的值。
	params chatParam
}

var (
	pendingMu    sync.Mutex
	pendingQueue = map[string][]pendingMsg{}
)

// EnqueuePending 把插嘴消息加入 session 的 pending 队列（send 时 IsActive 为真）。
func EnqueuePending(sid string, m pendingMsg) {
	pendingMu.Lock()
	pendingQueue[sid] = append(pendingQueue[sid], m)
	pendingMu.Unlock()
}

// DrainPending 取出并清空 session 的全部 pending 插嘴消息。
// 消费点 1（MessageInjector）与消费点 2（runChat 结束后启动新一轮）共用；
// 两者不会并发（injector 只在 emit 循环内调用，defer 在 emit 完成后执行）。
func DrainPending(sid string) []pendingMsg {
	pendingMu.Lock()
	msgs := pendingQueue[sid]
	delete(pendingQueue, sid)
	pendingMu.Unlock()
	return msgs
}

// HasPending 返回 session 是否还有排队中的插嘴消息。
func HasPending(sid string) bool {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	return len(pendingQueue[sid]) > 0
}

// RemovePending 按 id 删除一条排队中的插嘴消息（用户取消）。
// 消息已被消费（DrainPending 取走）或 id 不存在时 no-op，幂等。
func RemovePending(sid, id string) {
	pendingMu.Lock()
	defer pendingMu.Unlock()
	msgs := pendingQueue[sid]
	for i, m := range msgs {
		if m.id == id {
			pendingQueue[sid] = append(msgs[:i], msgs[i+1:]...)
			return
		}
	}
}
