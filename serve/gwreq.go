package serve

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"
	"time"

	"bty/internal/gwproto"

	"github.com/coder/websocket"
	"go.xrfang.cn/hap/v2"
	"uuid"
)

// gwClient 封装 agent 侧 /conn 连接上的请求-响应能力：发送带 request_id
// 的信封并阻塞等待 gateway 回送的同 id 响应。连接断开时所有等待者立即失败。
type gwClient struct {
	conn    *websocket.Conn
	writeMu sync.Mutex // 序列化 WS 写操作（websocket 库要求单写者）
	pendMu  sync.Mutex
	pending map[string]chan gwproto.Envelope
}

var (
	gwcMu sync.RWMutex
	gwc   *gwClient // 当前活跃连接；断开后置 nil
)

// deliver 把响应信封分发给等待者；返回 false 表示无人等待（gateway 主动下发）。
func (gc *gwClient) deliver(env gwproto.Envelope) bool {
	gc.pendMu.Lock()
	ch, ok := gc.pending[env.RequestID]
	gc.pendMu.Unlock()
	if !ok {
		return false
	}
	select {
	case ch <- env:
	default:
	}
	return true
}

// failAllPending 连接断开时唤醒全部等待者，避免其干等超时。
func (gc *gwClient) failAllPending() {
	gc.pendMu.Lock()
	defer gc.pendMu.Unlock()
	for id, ch := range gc.pending {
		select {
		case ch <- gwproto.Envelope{
			Type: gwproto.TypeSyncError,
			Data: json.RawMessage(`{"code":"disconnected","message":"gateway 连接已断开"}`),
		}:
		default:
		}
		delete(gc.pending, id)
	}
}

// writeEnvelope 线程安全地写一帧信封。
func (gc *gwClient) writeEnvelope(env gwproto.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	gc.writeMu.Lock()
	defer gc.writeMu.Unlock()
	return gc.conn.Write(ctx, websocket.MessageText, data)
}

// gwRequest 经 /conn 发送一条请求并等待同 request_id 的响应。
// 返回的 Envelope 可能是正常应答，也可能是 sync_error，由调用方按 Type 分派。
func gwRequest(typ, target string, payload any, timeout time.Duration) (gwproto.Envelope, error) {
	gwcMu.RLock()
	gc := gwc
	gwcMu.RUnlock()
	if gc == nil {
		return gwproto.Envelope{}, errors.New("未连接到 gateway")
	}
	reqID := uuid.NewV4().String()
	respCh := make(chan gwproto.Envelope, 1)
	gc.pendMu.Lock()
	gc.pending[reqID] = respCh
	gc.pendMu.Unlock()
	defer func() {
		gc.pendMu.Lock()
		delete(gc.pending, reqID)
		gc.pendMu.Unlock()
	}()

	data, err := json.Marshal(payload)
	if err != nil {
		return gwproto.Envelope{}, err
	}
	if err := gc.writeEnvelope(gwproto.Envelope{Type: typ, RequestID: reqID, Target: target, Data: data}); err != nil {
		return gwproto.Envelope{}, err
	}
	select {
	case env := <-respCh:
		return env, nil
	case <-time.After(timeout):
		return gwproto.Envelope{}, errors.New("gateway 应答超时")
	}
}

// syncErrorReply 把 sync_error 信封转成 HTTP 错误响应。
func syncErrorReply(env gwproto.Envelope) any {
	var e gwproto.SyncErrorData
	_ = json.Unmarshal(env.Data, &e)
	if e.Message == "" {
		e.Message = "gateway 返回未知错误"
	}
	status := http.StatusBadGateway
	switch e.Code {
	case "bad_request":
		status = http.StatusBadRequest
	case "target_offline":
		status = http.StatusNotFound
	}
	return hap.Reply(status).WithHelp("%s", e.Message)
}
