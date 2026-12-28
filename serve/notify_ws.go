package serve

import (
	"context"
	"net/http"
	"sync"

	"github.com/coder/websocket"
	"go.xrfang.cn/act"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// 通知下行推送通道：纯单向。客户端发来的消息一律忽略，无 ack/序号/续传；
// 推送丢失由前端在 WS 建连/重连时主动拉取收件箱兜底。

// notifyConn 是一条 /ws/notify 连接。写操作用 mu 串行化：coder/websocket
// 禁止同一连接并发写，而 pushToUser 可能从多个 goroutine 同时触发。
type notifyConn struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

// notifyRegistry 按 uid 维护在线连接集合。
var notifyRegistry = struct {
	sync.Mutex
	conns map[uint64]map[*notifyConn]struct{}
}{conns: make(map[uint64]map[*notifyConn]struct{})}

func notifyRegister(uid uint64, nc *notifyConn) {
	notifyRegistry.Lock()
	defer notifyRegistry.Unlock()
	set := notifyRegistry.conns[uid]
	if set == nil {
		set = make(map[*notifyConn]struct{})
		notifyRegistry.conns[uid] = set
	}
	set[nc] = struct{}{}
}

func notifyUnregister(uid uint64, nc *notifyConn) {
	notifyRegistry.Lock()
	defer notifyRegistry.Unlock()
	if set := notifyRegistry.conns[uid]; set != nil {
		delete(set, nc)
		if len(set) == 0 {
			delete(notifyRegistry.conns, uid)
		}
	}
}

// pushToUser 向指定用户的全部在线连接推送 payload（已编码的 JSON）。
// 单条连接写失败即关闭并注销该连接；其余连接不受影响。
func pushToUser(uid uint64, payload []byte) {
	notifyRegistry.Lock()
	set := notifyRegistry.conns[uid]
	conns := make([]*notifyConn, 0, len(set))
	for nc := range set {
		conns = append(conns, nc)
	}
	notifyRegistry.Unlock()
	for _, nc := range conns {
		nc.mu.Lock()
		err := nc.conn.Write(context.Background(), websocket.MessageText, payload)
		nc.mu.Unlock()
		if err != nil {
			nc.conn.Close(websocket.StatusGoingAway, "write failed")
			notifyUnregister(uid, nc)
		}
	}
}

// handleNotifyWS 接受通知推送连接。鉴权复用 device 中间件 + requireLogin
// （session cookie），与 /ws（chat）同一套模式。
func handleNotifyWS(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	if uid == 0 {
		unauthorized(w, r)
		http.Error(w, "Unauthorized", http.StatusUnauthorized)
		return nil
	}
	if !checkOrigin(r) {
		http.Error(w, "forbidden origin", http.StatusForbidden)
		return nil
	}
	var conn *websocket.Conn
	defer act.Catch(func(err error) error {
		if conn != nil {
			conn.Close(websocket.StatusInternalError, "")
		}
		return err
	})
	act.Ensure(websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})).Scan(&conn)
	nc := &notifyConn{conn: conn}
	notifyRegister(uid, nc)
	defer notifyUnregister(uid, nc)
	// 读 goroutine：丢弃一切客户端消息，读错误（含对端断开）即退出，
	// 由 defer 完成注销；连接生命周期由本 handler 的返回收尾。
	for {
		if _, _, err := conn.Read(r.Context()); err != nil {
			return nil
		}
	}
}

func registerNotifyWS() {
	hap.Register(api.New("/ws/notify").WithHandlers(
		handler.ANY().WithActions(requireLogin, handleNotifyWS).WithHelp("连接通知下行推送通道（单向）"),
	))
}
