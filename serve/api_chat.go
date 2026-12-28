package serve

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/coder/websocket"
	"go.xrfang.cn/act"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

func handleWebSocket(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := uidFromRequest(r)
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
	// ReadLimit 提到 16MB，覆盖长 thinking 流的 user 消息（含 base64 图片）。
	conn.SetReadLimit(1 << 24)
	go func() {
		ticker := time.NewTicker(60 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ticker.C:
				ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
				err := conn.Ping(ctx)
				cancel()
				if err != nil {
					conn.Close(websocket.StatusGoingAway, "ping timeout")
					return
				}
			case <-r.Context().Done():
				return
			}
		}
	}()
	type inbound struct {
		msg wsMessage
	}
	mch := make(chan inbound, 1)
	go func() {
		defer act.Catch(func(err error) error {
			close(mch)
			return nil
		})
		for {
			_, data, err := conn.Read(r.Context())
			if err != nil {
				return
			}
			var msg wsMessage
			if json.Unmarshal(data, &msg) == nil {
				mch <- inbound{msg: msg}
			}
		}
	}()
	var currentUnsub func()
	// 注册 wsconn：meta 事件由 OnMetaEmit 回调主动推送给该用户的所有 wsconn，
	// 不再需要 per-session 订阅。wsconn 断开时 unregisterConn 清理。
	wc := registerConn(uid, conn)
	// ensureSinkSub 保证 send 时 sink.writers 里有当前 conn 的 wsWriter，
	// 否则 sink.WriteChunk → fanout 时 writers 为空，chunk 全部丢失（仅 meta 能送达）。
	//
	// 触发场景：前端刷新浏览器后没点 sidebar（不会发 watch），直接发 send。
	// 老 code 的 case "send" 假设前端一定先 watch 过，但 watch 仅在点 session tab 触发，
	// 任何"刷新后直接发"或"ws 重连后发"的路径都会让 wsWriter 不在 writers 中。
	//
	// 行为：
	//   - sink.WriterCount() > 0：说明 watch 已 Subscribe 过，不重复
	//   - 否则：unsub 前一个 wsWriter，Subscribe 新 wsWriter，replay buffer 给前端
	ensureSinkSub := func(sid string) {
		sink := getOrCreate(sid)
		if sink.WriterCount() > 0 {
			return
		}
		if currentUnsub != nil {
			currentUnsub()
		}
		currentUnsub = sink.Subscribe(newWsWriter(wc, sid))
		replayMsgs := 0
		for _, chunks := range sink.ReplaySince(0) {
			for _, c := range chunks {
				wc.send(r.Context(), sid, "chunk", c)
				replayMsgs++
			}
		}
		if replayMsgs > 0 {
			chatlog("send auto-watch replay", "sid", sid, "msgs", replayMsgs)
		}
		wc.send(r.Context(), sid, "sync", syncState{State: "live"})
	}
	defer func() {
		if currentUnsub != nil {
			currentUnsub()
		}
		unregisterConn(uid, wc)
	}()
	for ib := range mch {
		switch ib.msg.Type {
		case "watch":
			sid, ok := ensureSession(uid, ib.msg.SessionID, wc, r.Context())
			if !ok {
				continue
			}
			// 解析 from_seq（前端续传点；省略或 0 = 全量回放）
			var wdat watchInput
			if len(ib.msg.Data) > 0 {
				_ = json.Unmarshal(ib.msg.Data, &wdat)
			}
			chatlog("watch", "sid", sid, "from_seq", wdat.FromSeq)
			if currentUnsub != nil {
				currentUnsub()
			}
			sink := getOrCreate(sid)
			currentUnsub = sink.Subscribe(newWsWriter(wc, sid))
			replayMsgs := 0
			for _, chunks := range sink.ReplaySince(wdat.FromSeq) {
				for _, c := range chunks {
					wc.send(r.Context(), sid, "chunk", c)
					replayMsgs++
				}
			}
			if replayMsgs > 0 {
				chatlog("watch replay", "sid", sid, "msgs", replayMsgs)
			}
			wc.send(r.Context(), sid, "sync", syncState{State: "live"})
		case "send":
			sid := ib.msg.SessionID
			if sid == "" {
				continue
			}
			var input sendInput
			if json.Unmarshal(ib.msg.Data, &input) != nil {
				chatlog("send decode fail", "sid", sid, "err", "invalid json")
				wc.send(r.Context(), sid, "error", chatError{Message: "消息格式错误"})
				continue
			}
			// 发送即权威：send 帧携带的 vendor/model 就是本轮使用的模型，
			// 记录到内存供 session list/meta 透出，前端切回会话时恢复选择器。
			// 插嘴帧同样记录（插嘴帧的 model 是下一轮的模型）；不落盘、不写 DB。
			SetSessionModel(sid, input.Vendor, input.Model)
			if input.Content == "" && len(input.Refs) == 0 {
				chatlog("send empty", "sid", sid)
				wc.send(r.Context(), sid, "error", chatError{Message: "消息内容不能为空"})
				continue
			}
			// 本轮参数解析：帧值 > jsonl 最后一条真实 user 消息 > 全局默认（逐字段）。
			// 不做任何回写：本轮生效值由 runChat 随本轮 user 消息落盘，即成为下一轮基线。
			// 插嘴帧同样解析，但不影响在跑的那一轮。
			var defaults chatParam
			defaults.Load(cf.DB())
			sel := resolveChatParams(defaults, loadSessionBaseline(uid, sid), input.Params)
			chatlog("send", "sid", sid, "content_len", len(input.Content),
				"frame_params", input.Params != nil,
				"temperature", sel.Temperature, "reasoning", sel.Reasoning)
			ensureSinkSub(sid) // 保证 chunk 也能送达（刷新后直接发消息不丢 chunk）
			// 显式 ack：runChat 异步启动，前端需要知道"已收到"以区分
			// "没收到"与"收到但被 Register 的旧 ctx 立即 cancel"。
			wc.send(r.Context(), sid, "ack", nil)
			if IsActive(sid) {
				// LLM 输出中：插嘴入队，不中断当前生成（queue 语义，见 tasks/llm-stream-interrupt）。
				EnqueuePending(sid, pendingMsg{
					id:      input.ID,
					content: input.Content,
					vendor:  input.Vendor,
					model:   input.Model,
					refs:    input.Refs,
					params:  sel,
				})
				chatlog("interrupt queued", "sid", sid)
			} else {
				go runChat(uid, sid, input.Content, input.Vendor, input.Model, sel, input.Refs, input.ID)
			}
		case "retry-now":
			sid := ib.msg.SessionID
			if sid == "" {
				continue
			}
			if _, ok := ensureSession(uid, sid, wc, r.Context()); !ok {
				continue
			}
			signalRetryNow(sid)
			wc.send(r.Context(), sid, "ack", nil)

		case "cancel":
			sid := ib.msg.SessionID
			if sid == "" {
				continue
			}
			if _, ok := ensureSession(uid, sid, wc, r.Context()); !ok {
				continue
			}
			hit := CancelByUser(sid)
			chatlog("cancel", "sid", sid, "hit", hit, "by", "ws-cancel")
		case "cancel-interrupt":
			sid := ib.msg.SessionID
			if sid == "" {
				continue
			}
			var ci struct {
				ID string `json:"id"`
			}
			if json.Unmarshal(ib.msg.Data, &ci) != nil {
				chatlog("cancel-interrupt decode fail", "sid", sid)
				continue
			}
			RemovePending(sid, ci.ID)
			wc.send(r.Context(), sid, "ack", nil)
			chatlog("interrupt cancelled", "sid", sid, "id", ci.ID)
		}
	}
	return nil
}

func registerChat() {
	hap.Register(api.New("/ws").WithHandlers(
		handler.ANY().WithActions(handleWebSocket).WithHelp("连接聊天 WebSocket 通道"),
	))
}
