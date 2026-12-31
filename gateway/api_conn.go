package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"bty/internal/gwproto"
	"bty/internal/keyex"

	"github.com/coder/websocket"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/yal"
	"uuid"
)

// agentConn 描述一个已通过 apikey 鉴权并保持连接的 agent。
// 除心跳外，还承载 gw -> agent 的请求-响应消息交换（如 auth_verify）。
type agentConn struct {
	name        string
	conn        *websocket.Conn
	connectedAt time.Time
	dataPort    int // 从 DB 恢复的固定数据面端口

	// pending 保存等待响应的请求：request_id -> 响应通道。
	pending   map[string]chan gwproto.Envelope
	pendingMu sync.Mutex
	writeMu   sync.Mutex // 序列化 WS 写操作（websocket 库要求单写者）
}

// sendRequest 发送一条请求消息并阻塞等待同 request_id 的响应信封，
// 保留响应的原始 Type（如 sync_error），由调用方区分处理。超时由 ctx 控制。
func (ac *agentConn) sendRequest(ctx context.Context, typ string, payload any) (reply gwproto.Envelope, err error) {
	defer act.Catch(&err)
	reqID := uuid.NewV4().String()
	respCh := make(chan gwproto.Envelope, 1)

	ac.pendingMu.Lock()
	ac.pending[reqID] = respCh
	ac.pendingMu.Unlock()
	defer func() {
		ac.pendingMu.Lock()
		delete(ac.pending, reqID)
		ac.pendingMu.Unlock()
	}()

	data := act.Ensure(json.Marshal(payload)).Get[[]byte](0)
	env := act.Ensure(json.Marshal(gwproto.Envelope{Type: typ, RequestID: reqID, Data: data})).Get[[]byte](0)

	ac.writeMu.Lock()
	err = ac.conn.Write(ctx, websocket.MessageText, env)
	ac.writeMu.Unlock()
	act.Assert(err)

	select {
	case reply := <-respCh:
		return reply, nil
	case <-ctx.Done():
		return gwproto.Envelope{}, ctx.Err()
	}
}

// sendAuthVerify 向 agent 发送 auth_verify 并阻塞等待 auth_reply，超时由 ctx 控制。
func (ac *agentConn) sendAuthVerify(ctx context.Context, login, passwd string) (*gwproto.AuthReplyData, error) {
	raw, err := ac.sendRequest(ctx, gwproto.TypeAuthVerify, gwproto.AuthVerifyData{
		Login:  login,
		Passwd: passwd,
	})
	if err != nil {
		return nil, err
	}
	var reply gwproto.AuthReplyData
	if err := json.Unmarshal(raw.Data, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// sendOpenDataConn 向 agent 发送 open_data_conn 并阻塞等待 data_conn_ack。
// 失败/超时由 pairBrowserConn 处理（关 browser_conn + 清 pendingConns）。
func (ac *agentConn) sendOpenDataConn(ctx context.Context, connID string, dataPort int) (*gwproto.DataConnAckData, error) {
	raw, err := ac.sendRequest(ctx, gwproto.TypeOpenDataConn, gwproto.OpenDataConnData{ConnID: connID, DataPort: dataPort})
	if err != nil {
		return nil, err
	}
	var reply gwproto.DataConnAckData
	if err := json.Unmarshal(raw.Data, &reply); err != nil {
		return nil, err
	}
	return &reply, nil
}

// sendSessionCheck 向 agent 发送 session_check 并阻塞等待校验结果，
// 超时由 ctx 控制。通信失败一律视为会话无效。
func (ac *agentConn) sendSessionCheck(ctx context.Context, deviceUUID string) (bool, error) {
	raw, err := ac.sendRequest(ctx, gwproto.TypeSessionCheck, gwproto.SessionCheckData{DeviceUUID: deviceUUID})
	if err != nil {
		return false, err
	}
	var reply gwproto.SessionCheckReplyData
	if err := json.Unmarshal(raw.Data, &reply); err != nil {
		return false, err
	}
	return reply.Valid, nil
}

// writeEnvelope 向 agent 连接写一条消息。写操作经 writeMu 序列化，
// 与 Ping / sendRequest 共用单写者约束。
func (ac *agentConn) writeEnvelope(env gwproto.Envelope) error {
	data, err := json.Marshal(env)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ac.writeMu.Lock()
	err = ac.conn.Write(ctx, websocket.MessageText, data)
	ac.writeMu.Unlock()
	return err
}

// sendSyncError 向发起方回 sync_error。
func (ac *agentConn) sendSyncError(requestID, code, msg string) {
	data, _ := json.Marshal(gwproto.SyncErrorData{Code: code, Message: msg})
	_ = ac.writeEnvelope(gwproto.Envelope{Type: gwproto.TypeSyncError, RequestID: requestID, Data: data})
}

// handleSyncListAgents 处理 sync_list_agents：查 agents 表直答全部
// agent 名（排除发起方）。gateway 只提供名单，不经手任何配置数据。
func handleSyncListAgents(ac *agentConn, db *sql.DB, requestID string) {
	names := []string{}
	rows := dbop.Query(db, "SELECT name FROM agents WHERE name<>? ORDER BY name", ac.name)
	dbop.FetchRow(rows, func(r dbop.Record) bool {
		names = append(names, r.Str("name"))
		return true
	})
	data, err := json.Marshal(gwproto.SyncAgentsReplyData{Agents: names})
	if err != nil {
		ac.sendSyncError(requestID, "internal", err.Error())
		return
	}
	_ = ac.writeEnvelope(gwproto.Envelope{Type: gwproto.TypeSyncAgentsReply, RequestID: requestID, Data: data})
}

// handleSyncFetch 处理 sync_fetch：按信封 Target 找到源 agent 连接，
// payload 原样转发并等待 sync_data，再以原 request_id 回给发起方。
// gateway 不理解 payload；目标离线或应答超时立即回 sync_error。
func handleSyncFetch(ac *agentConn, env gwproto.Envelope) {
	if env.Target == "" {
		ac.sendSyncError(env.RequestID, "bad_request", "缺少目标 agent")
		return
	}
	agentsMu.RLock()
	target := agents[env.Target]
	agentsMu.RUnlock()
	if target == nil {
		ac.sendSyncError(env.RequestID, "target_offline", "目标 agent 不在线: "+env.Target)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := target.sendRequest(ctx, gwproto.TypeSyncFetch, env.Data)
	if err != nil {
		ac.sendSyncError(env.RequestID, "fetch_failed", "源 agent 应答失败: "+err.Error())
		return
	}
	// 保留源 agent 应答的原始类型（sync_data 或 sync_error），不得洗白成成功信封
	reply.RequestID = env.RequestID
	_ = ac.writeEnvelope(reply)
}

// 全局 agent 在线表：agent name -> 当前连接。
// 同一 agent 重连时覆盖旧条目；老连接会被显式关闭以释放资源。
var (
	agentsMu sync.RWMutex
	agents   = map[string]*agentConn{}
)

// handleAgentConn 处理 /conn：agent 用 Bearer apikey 升级 WebSocket。
//
// 鉴权链路：
//  1. Authorization 头必须为 "Bearer <apikey>"，apikey 非空。
//  2. 用 keyex.HashAPIKey 计算摘要，去 agents 表里按 name 匹配：
//     注册流程在 verify 阶段把 agent 发来的 apikey 摘要落表，所以必须
//     按 hash 比对，绝不能在 gateway 内存里存明文 apikey。
//  3. 校验通过后维护在线连接表；旧连接会被覆盖。
//  4. 外部 agent（data_port < 0）不走 /conn，直接 403。
//
// 与 serve/api_chat.go 的 /ws 一致：handler 自己接管 w/r（http.Error 或
// websocket.Accept），返回 nil 让 hap 不再写响应。
func handleAgentConn(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(_ *arg.Args, w http.ResponseWriter, r *http.Request) any {
		authz := r.Header.Get("Authorization")
		const prefix = "Bearer "
		if !strings.HasPrefix(authz, prefix) {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return nil
		}
		apiKey := strings.TrimSpace(authz[len(prefix):])
		if apiKey == "" {
			http.Error(w, "empty api key", http.StatusUnauthorized)
			return nil
		}
		hash := keyex.HashAPIKey(apiKey)
		row := dbop.QueryRow(db, "SELECT name, data_port FROM agents WHERE key_hash=?", hash)
		if row == nil {
			http.Error(w, "invalid api key", http.StatusUnauthorized)
			return nil
		}
		name := row.Str("name")
		dataPort := int(row.Int("data_port"))
		if isExternalAgent(dataPort) {
			http.Error(w, "external agent cannot connect via /conn", http.StatusForbidden)
			return nil
		}

		// 握手即上报版本：优先 header，兼容 query 参数；为空不覆盖。
		ver := strings.TrimSpace(r.Header.Get("X-Agent-Version"))
		if ver == "" {
			ver = strings.TrimSpace(r.URL.Query().Get("version"))
		}
		if ver != "" {
			if _, err := db.Exec("UPDATE agents SET version=?, updated=? WHERE name=?", ver, time.Now().Unix(), name); err != nil {
				yal.Log("gateway: agent {{name}} 版本上报失败: {{err}}", "name", name, "err", err)
			}
		}

		// 升级 WebSocket：跳过 origin 检查，因为 agent 是命令行客户端，
		// 不带 Origin 头，服务端若强制校验会直接握手失败。
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			// Accept 内部已经写过错误响应；必须留日志，否则握手故障不可见。
			yal.Log("gateway: agent {{name}} WebSocket 升级失败: {{err}}",
				"name", name, "err", err)
			return nil
		}
		// 16MB 上限，与 serve/api_chat.go 保持一致。
		c.SetReadLimit(1 << 24)

		// 同一 agent 重连：覆盖旧连接前先关闭它，避免泄露 goroutine。
		// 数据面 listener 同步先关，避免新连接重绑端口失败。
		agentsMu.Lock()
		if old, ok := agents[name]; ok {
			_ = old.conn.Close(websocket.StatusGoingAway, "replaced")
		}
		stopDataListener(name)
		ac := &agentConn{
			name:        name,
			conn:        c,
			connectedAt: time.Now(),
			dataPort:    dataPort,
			pending:     map[string]chan gwproto.Envelope{},
		}
		agents[name] = ac
		agentsMu.Unlock()
		yal.Log("gateway: agent {{name}} 上线 port={{port}}", "name", name, "port", dataPort)

		// agent 上线即启动其数据面 listener；范围外旧值保留并告警。
		if dataPort > 0 {
			if dataPort < dataPortLow || dataPort > dataPortHigh {
				yal.Log("gateway: agent {{name}} data_port {{port}} out of range [{{low}},{{high}}], kept",
					"name", name, "port", dataPort, "low", dataPortLow, "high", dataPortHigh)
			}
			startDataListener(ac)
		}

		defer func() {
			agentsMu.Lock()
			if cur, ok := agents[name]; ok && cur.conn == c {
				yal.Log("gateway: agent {{name}} 下线 在线时长={{dur}}",
					"name", name, "dur", time.Since(ac.connectedAt).Round(time.Second))
				delete(agents, name)
				stopDataListener(name)
			}
			agentsMu.Unlock()
			_ = c.Close(websocket.StatusNormalClosure, "")
		}()

		// 存活循环：定时 ping；Ping 与 sendRequest 都是写操作，
		// 共用 writeMu 序列化（websocket 库要求单写者）。
		ctx, cancel := context.WithCancel(r.Context())
		defer cancel()
		go func() {
			ticker := time.NewTicker(60 * time.Second)
			defer ticker.Stop()
			for {
				select {
				case <-ticker.C:
					pingCtx, pcancel := context.WithTimeout(ctx, 10*time.Second)
					ac.writeMu.Lock()
					err := c.Ping(pingCtx)
					ac.writeMu.Unlock()
					if err != nil {
						pcancel()
						_ = c.Close(websocket.StatusGoingAway, "ping timeout")
						return
					}
					pcancel()
				case <-ctx.Done():
					return
				}
			}
		}()

		// 读循环：按 type 通用分发；带 request_id 的响应类消息
		// 路由到等待方，其余消息忽略。
		for {
			_, data, err := c.Read(ctx)
			if err != nil {
				return nil
			}
			var env gwproto.Envelope
			if json.Unmarshal(data, &env) != nil {
				continue
			}
			switch env.Type {
			case gwproto.TypeSyncListAgents:
				go handleSyncListAgents(ac, db, env.RequestID)
				continue
			case gwproto.TypeSyncFetch:
				go handleSyncFetch(ac, env)
				continue
			case gwproto.TypeAuthReply, gwproto.TypeDataConnAck, gwproto.TypeSyncData, gwproto.TypeSyncError, gwproto.TypeSessionCheckReply:
			default:
				continue
			}
			ac.pendingMu.Lock()
			if ch, ok := ac.pending[env.RequestID]; ok {
				select {
				case ch <- env:
				default:
				}
				delete(ac.pending, env.RequestID)
			}
			ac.pendingMu.Unlock()
		}
	}
}

func apiConn(db *sql.DB) {
	hap.Register(api.New("/conn").WithHandlers(
		handler.ANY().WithActions(handleAgentConn(db)).WithHelp("Agent 登录 WebSocket"),
	))
}
