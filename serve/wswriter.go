package serve

import (
	"context"
	"encoding/json"

	"github.com/coder/websocket"
)

// wsWriter 把消息推给当前 WS 连接。
//
// 写操作必须经 wc.writeMu 串行化：同一连接上还有控制帧（wc.send）与
// meta 推送（metaLoop）在并发写，coder/websocket 禁止并发写。
// 所有消息共用 WriteMessage 接口，内部统一包成 wsMessage{Type, SessionID, Data}。
type wsWriter struct {
	wc        *wsConn
	sessionID string
}

// newWsWriter 构造一个把 chunk 推给当前 WS 的 chatWriter。
func newWsWriter(wc *wsConn, sessionID string) chatWriter {
	return &wsWriter{wc: wc, sessionID: sessionID}
}

func (w *wsWriter) WriteMessage(typ string, data json.RawMessage) error {
	w.wc.writeMu.Lock()
	defer w.wc.writeMu.Unlock()
	msg := wsMessage{Type: typ, SessionID: w.sessionID, Data: data}
	b, _ := json.Marshal(msg)
	// 用 background ctx：chunk 推送是 fire-and-forget，不应被外层 ctx 取消
	return w.wc.conn.Write(context.Background(), websocket.MessageText, b)
}
