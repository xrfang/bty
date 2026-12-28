package serve

import (
	"context"
	"encoding/json"
	"sync"

	"github.com/coder/websocket"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

// metaMsg 是 wsConn.metaCh 的载荷。
type metaMsg struct {
	sid  string
	meta metaEvent
}

// wsConn 包装一个 WebSocket 连接，附带一个 meta 事件缓冲队列。
// 每个 wsconn 一个 metaCh + 一个 goroutine：meta 事件非阻塞入队，
// goroutine 串行写 conn。wsconn 断开时 close metaCh，goroutine 自动退出。
type wsConn struct {
	conn   *websocket.Conn
	metaCh chan metaMsg // 缓冲 16，满则丢
	// 串行化对 conn 的全部写操作：控制帧（send）、meta 推送（metaLoop）、
	// chunk fanout（wsWriter）必须共用这一把锁，coder/websocket 禁止并发写。
	writeMu sync.Mutex
}

// 全局 wsconn 注册表：uid -> 该用户的活跃 wsconn 列表。
// registerConn / unregisterConn 在 wsconn 生命周期两端调用。
// pushMetaToUser 在 EmitMeta 回调里调用，把 meta 事件推给该用户的所有 tab。
var (
	userConnsMu sync.RWMutex
	userConns   = make(map[uint64][]*wsConn)
)

// registerConn 创建 wsConn 并加入注册表，启动 meta 推送 goroutine。
func registerConn(uid uint64, conn *websocket.Conn) *wsConn {
	wc := &wsConn{
		conn:   conn,
		metaCh: make(chan metaMsg, 16),
	}
	userConnsMu.Lock()
	userConns[uid] = append(userConns[uid], wc)
	userConnsMu.Unlock()
	go wc.metaLoop()
	return wc
}

// unregisterConn 从注册表移除 wsConn，close metaCh 让 goroutine 退出。
func unregisterConn(uid uint64, wc *wsConn) {
	userConnsMu.Lock()
	conns := userConns[uid]
	for i, c := range conns {
		if c == wc {
			userConns[uid] = append(conns[:i], conns[i+1:]...)
			break
		}
	}
	if len(userConns[uid]) == 0 {
		delete(userConns, uid)
	}
	userConnsMu.Unlock()
	close(wc.metaCh)
}

// send 序列化并发送一条 WS 消息；失败时 panic 被 act.Catch 恢复，不崩溃。
func (wc *wsConn) send(ctx context.Context, sessionID, typ string, data any) {
	defer act.Catch(nil)
	// 与 wsWriter.WriteMessage（chunk fanout）共用同一把锁：coder/websocket
	// 不允许并发写，控制帧 / meta / chunk 任意两者碰撞都会丢帧或损坏帧流。
	wc.writeMu.Lock()
	defer wc.writeMu.Unlock()
	raw, _ := json.Marshal(data)
	msg := wsMessage{Type: typ, SessionID: sessionID, Data: raw}
	b, err := json.Marshal(msg)
	act.Assert(err)
	act.Assert(wc.conn.Write(ctx, websocket.MessageText, b))
}

// metaLoop 串行读取 metaCh 并写入 WS 连接。
// metaCh 关闭后 range 退出，goroutine 结束。
func (wc *wsConn) metaLoop() {
	for m := range wc.metaCh {
		// 用 background ctx：meta 推送是 fire-and-forget，
		// 不应被 HTTP request ctx（wsconn 断开时取消）阻塞。
		wc.send(context.Background(), m.sid, "session-meta", m.meta)
	}
}

// pushMetaToUser 把 meta 事件非阻塞投递给该用户的所有 wsconn。
// 缓冲满则丢弃（与原 channel fanout 语义一致）。
func pushMetaToUser(uid uint64, sid string, meta metaEvent) {
	userConnsMu.RLock()
	conns := userConns[uid]
	userConnsMu.RUnlock()
	for _, wc := range conns {
		select {
		case wc.metaCh <- metaMsg{sid: sid, meta: meta}:
		default:
		}
	}
}

// sessionOwner 查 session 的 owner uid。
// meta 事件频率极低（每个 session 生命周期内几次），DB 开销可忽略。
func sessionOwner(sid string) uint64 {
	row := dbop.QueryRow(cf.DB(), "SELECT user_id FROM sessions WHERE id=? LIMIT 1", sid)
	if row == nil {
		return 0
	}
	return row.Uint("user_id")
}
