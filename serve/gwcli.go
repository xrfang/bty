package serve

import (
	"context"
	"crypto/tls"
	"database/sql"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"bty/internal"
	"bty/internal/gwproto"

	"github.com/coder/websocket"
	"go.xrfang.cn/dbop/v2"
)

// gwStatus 描述后台 gateway 客户端的当前状态。
//
// 线程安全：所有读写都通过 gwMu 保护。/api/gwconn 会高频轮询（前端
// 展示需要），所以 RLock + 拷贝快照，避免阻塞重连逻辑。
type gwStatus struct {
	Connected  bool
	GatewayURL string
	Since      int64 // 上次状态变化时的 unix 时间戳；前端可用来显示"已连接 X 秒"
	LastError  string
}

var (
	gwMu    sync.RWMutex
	gwState = gwStatus{}
	// gwLiveURL/gwLiveKey 记录当前 ws 连接所用的注册信息，供 gwReconcile 判断
	// 连接是否已落后于 config。与 gwc 同生命周期，由 gwMu 保护。
	gwLiveURL string
	gwLiveKey string
)

// setGwLiveReg 记录当前连接的注册信息：建连时写入，断开时置空。
func setGwLiveReg(url, key string) {
	gwMu.Lock()
	defer gwMu.Unlock()
	gwLiveURL, gwLiveKey = url, key
}

// getGwLiveReg 返回当前连接所用的注册信息；无活跃连接时为两个空串。
func getGwLiveReg() (string, string) {
	gwMu.RLock()
	defer gwMu.RUnlock()
	return gwLiveURL, gwLiveKey
}

// getGwStatus 返回当前状态的快照，供 /api/gwconn 返回给前端。
func getGwStatus() gwStatus {
	gwMu.RLock()
	defer gwMu.RUnlock()
	return gwState
}

// setGwStatus 原子地更新 gw 状态，并在状态变化时刷新 Since 时间戳。
func setGwStatus(connected bool, url, lastErr string) {
	gwMu.Lock()
	defer gwMu.Unlock()
	prev := gwState.Connected
	gwState.Connected = connected
	gwState.GatewayURL = url
	gwState.LastError = lastErr
	if prev != connected {
		gwState.Since = time.Now().Unix()
	}
}

// loadAgentConfig 从 config 表读取 agent 注册信息。返回空串表示未注册。
func loadAgentConfig(db *sql.DB, key string) string {
	row := dbop.QueryRow(db, "SELECT val FROM config WHERE key=?", key)
	if row == nil {
		return ""
	}
	return row.Str("val")
}

// startGatewayClient 启动后台 gateway 连接 goroutine。
// 进程内只启动一次；gatewayLoop 每轮重读 config，未注册时空转等待，
// 注册（或更换注册码）后无需重启即自动建连。
//
// 调用方负责保证 db 在生命周期内有效。函数立即返回，不阻塞启动流程。
func startGatewayClient(db *sql.DB) {
	gwLoopOnce.Do(func() {
		go gatewayLoop(db)
		go gwReconcile(db)
	})
}

var gwLoopOnce sync.Once

// gwWake 容量 1 的唤醒通道：kickGateway 借此打断 gatewayLoop 的退避等待。
// 信号发出后留存在通道里，直到下一次等待消费，因此不会丢。
var gwWake = make(chan struct{}, 1)

// wakeGateway 非阻塞地发出唤醒信号。
func wakeGateway() {
	select {
	case gwWake <- struct{}{}:
	default:
	}
}

// gwBackoffWait 等待 d 后返回 false；被 wakeGateway 唤醒则提前返回 true。
func gwBackoffWait(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return false
	case <-gwWake:
		return true
	}
}

// kickGateway 唤醒 gatewayLoop 并关闭当前到 gateway 的连接，促使它重读 config 重连。
// dialGateway 阻塞在 c.Read 上，不主动断开旧连接，更换注册码后不会生效。
func kickGateway() {
	// 循环可能正卡在退避等待中（此时没有活跃连接可关），先发唤醒信号。
	wakeGateway()
	gwcMu.RLock()
	c := gwc
	gwcMu.RUnlock()
	if c == nil {
		return
	}
	// Conn 除 Read/Reader 外的方法可并发调用，Close 会打断阻塞中的 Read。
	_ = c.conn.Close(websocket.StatusNormalClosure, "")
}

// gwReconcile 定期对账当前连接的注册信息与 config：不一致则踢掉连接，
// 交给 gatewayLoop 用新配置重连。只做本地比对，不发起任何网络探测；
// 连接级的心跳保活由 dialGateway 内的心跳协程负责，两者分工不同。
func gwReconcile(db *sql.DB) {
	for {
		time.Sleep(time.Minute)
		url := loadAgentConfig(db, "agent.reg_url")
		key := loadAgentConfig(db, "agent.reg_key")
		liveURL, liveKey := getGwLiveReg()
		if liveURL == "" {
			continue // 无活跃连接，gatewayLoop 自会处理
		}
		if liveURL != url || liveKey != key {
			chatlog("gwcli: 注册信息已变更，重连 gateway", "old_url", liveURL, "new_url", url)
			kickGateway()
		}
	}
}

// gatewayLoop 维护一条到 gateway 的 ws 长连接；断线后指数退避重连。
//
// 退避策略：1s → 2s → 4s → ... → 30s 封顶。连接成功后重置。
// 每轮循环重读 config：未注册时空转轮询，注册后自动开始拨号，
// 更换注册码后下一轮即用新 key。
func gatewayLoop(db *sql.DB) {
	backoff := time.Second
	const maxBackoff = 30 * time.Second
	for {
		url := loadAgentConfig(db, "agent.reg_url")
		key := loadAgentConfig(db, "agent.reg_key")
		if url == "" || key == "" {
			setGwStatus(false, "", "not registered")
			gwBackoffWait(5 * time.Second)
			backoff = time.Second
			continue
		}
		connected, err := dialGateway(url, key, db)
		setGwStatus(false, url, err.Error())
		if connected {
			backoff = time.Second // 连接成功后重置退避，与注释一致
		}
		chatlog("gwcli: disconnected", "err", err.Error(), "retry_in", backoff.String())
		if gwBackoffWait(backoff) {
			// 被唤醒（注册信息已变更）：重置退避，立即重连
			backoff = time.Second
			continue
		}
		if backoff < maxBackoff {
			backoff *= 2
			if backoff > maxBackoff {
				backoff = maxBackoff
			}
		}
	}
}

// dialGateway 发起一次 ws 连接；阻塞到连接断开后返回错误。
// 成功升级时 setGwStatus(true)，便于 /api/gwconn 立即反映新状态。
//
// 保活机制（均在连接内，不依赖 gateway 侧新增协议）：
//   - 心跳协程：每 30s 发送 Ping，5s 内未收到 Pong 即视为连接失效，
//     关闭连接触发重连——休眠唤醒后半死连接由此被清除；
//   - 读超时兜底：单次 Read 90s 无任何消息（含 Pong/控制帧）即断开重连。
func dialGateway(url, apiKey string, db *sql.DB) (bool, error) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// InsecureSkipVerify=true：gateway 启动时用的是自签或裸 HTTP，
	// 客户端不应因证书校验失败而无法连接。
	opts := &websocket.DialOptions{
		HTTPHeader: http.Header{
			"Authorization":   []string{"Bearer " + apiKey},
			"X-Agent-Version": []string{internal.Version()},
		},
	}
	connURL := url + "/conn"
	c, _, err := websocket.Dial(ctx, connURL, opts)
	if err != nil {
		return false, err
	}
	c.SetReadLimit(1 << 24)
	setGwStatus(true, url, "")
	setGwLiveReg(url, apiKey)
	chatlog("gwcli: connected", "url", url)

	defer func() {
		_ = c.Close(websocket.StatusNormalClosure, "")
	}()

	// 注册请求-响应客户端；断开后置空并唤醒所有等待者
	cli := &gwClient{conn: c, pending: map[string]chan gwproto.Envelope{}}
	gwcMu.Lock()
	gwc = cli
	gwcMu.Unlock()
	defer func() {
		gwcMu.Lock()
		if gwc == cli {
			gwc = nil
		}
		gwcMu.Unlock()
		setGwLiveReg("", "")
		cli.failAllPending()
	}()
	// 心跳保活：定期 Ping，失败即关闭连接触发 gatewayLoop 重连
	go func() {
		t := time.NewTicker(30 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
				err := c.Ping(pctx)
				pcancel()
				if err != nil {
					chatlog("gwcli: 心跳失败，关闭连接", "err", err.Error())
					_ = c.Close(websocket.StatusAbnormalClosure, "ping timeout")
					return
				}
			}
		}
	}()
	// 无需显式处理。
	for {
		// 读超时兜底：单次 Read 90s 无消息即断开重连，防止半死连接阻塞
		rctx, rcancel := context.WithTimeout(ctx, 90*time.Second)
		_, data, err := c.Read(rctx)
		rcancel()
		if err != nil {
			if ctx.Err() == nil && rctx.Err() == context.DeadlineExceeded {
				chatlog("gwcli: 读超时")
			}
			return true, err
		}
		var env gwproto.Envelope
		if json.Unmarshal(data, &env) != nil {
			continue
		}
		// 先看是否有本地等待者（gwRequest 发出的请求的响应），有则分发
		if cli.deliver(env) {
			continue
		}
		switch env.Type {
		case gwproto.TypeAuthVerify:
			reply := verifyAgentCredentials(db, env)
			replyData, _ := json.Marshal(reply)
			if err := cli.writeEnvelope(gwproto.Envelope{
				Type:      gwproto.TypeAuthReply,
				RequestID: env.RequestID,
				Data:      replyData,
			}); err != nil {
				return true, err
			}
		case gwproto.TypeOpenDataConn:
			var req gwproto.OpenDataConnData
			if json.Unmarshal(env.Data, &req) != nil {
				continue
			}
			reply := dialDataPort(url, req.ConnID, req.DataPort)
			replyData, _ := json.Marshal(reply)
			if err := cli.writeEnvelope(gwproto.Envelope{
				Type:      gwproto.TypeDataConnAck,
				RequestID: env.RequestID,
				Data:      replyData,
			}); err != nil {
				return true, err
			}
		case gwproto.TypeSessionCheck:
			// 点击"进入"时的会话预检：browser 的 device cookie 经 gateway
			// 转来，查本 agent 的 device 表判定有效性。
			var req gwproto.SessionCheckData
			if json.Unmarshal(env.Data, &req) != nil {
				continue
			}
			_, ok := deviceLookup(req.DeviceUUID)
			replyData, _ := json.Marshal(gwproto.SessionCheckReplyData{Valid: ok})
			if err := cli.writeEnvelope(gwproto.Envelope{
				Type:      gwproto.TypeSessionCheckReply,
				RequestID: env.RequestID,
				Data:      replyData,
			}); err != nil {
				return true, err
			}
		case gwproto.TypeSyncFetch:
			// 源 agent 被动应答：先校验请求方提供的本机用户凭据，通过才打包配置。
			var fetch gwproto.SyncFetchData
			if err := json.Unmarshal(env.Data, &fetch); err != nil {
				return true, err
			}
			dump, err := verifySyncCredentials(db, fetch)
			typ := gwproto.TypeSyncData
			var data json.RawMessage
			if err == nil {
				data, _ = json.Marshal(dump)
			} else {
				typ = gwproto.TypeSyncError
				data, _ = json.Marshal(gwproto.SyncErrorData{Code: "unauthorized", Message: err.Error()})
			}
			if err := cli.writeEnvelope(gwproto.Envelope{
				Type:      typ,
				RequestID: env.RequestID,
				Data:      data,
			}); err != nil {
				return true, err
			}
		}
	}
}

// verifySyncCredentials 校验 sync_fetch 请求携带的用户凭据，通过则返回配置 dump。
func verifySyncCredentials(db *sql.DB, fetch gwproto.SyncFetchData) (gwproto.SyncDataData, error) {
	u := dbop.QueryRow(db, "SELECT passwd FROM users WHERE login=?", fetch.Login)
	if u == nil || !internal.VerifyPassword(u.Str("passwd"), fetch.Passwd) {
		return gwproto.SyncDataData{}, errors.New("用户名或密码错误")
	}
	return buildSyncData(db)
}

// verifyAgentCredentials 校验 gateway 转发来的用户凭据，成功则返回 agent 侧 uid，
// 并在 agent 自己的 device 表里签发一个 device uuid。
// agent 不再签发任何 token：身份真相留在各自的服务端表里。
func verifyAgentCredentials(db *sql.DB, env gwproto.Envelope) gwproto.AuthReplyData {
	var req gwproto.AuthVerifyData
	if err := json.Unmarshal(env.Data, &req); err != nil {
		return gwproto.AuthReplyData{Success: false, Error: "请求格式错误"}
	}
	u := dbop.QueryRow(db, "SELECT id, passwd FROM users WHERE login=?", req.Login)
	if u == nil || !internal.VerifyPassword(u.Str("passwd"), req.Passwd) {
		return gwproto.AuthReplyData{Success: false, Error: "用户名或密码错误"}
	}
	identity := identityFromUID(u.Uint("id"))
	// 登录成功即签发 device uuid，写入 agent 自己的 device 表；
	// gateway 拿到后种成浏览器 cookie，agent 侧凭此查表鉴权。
	uuid := bindDevice("", identity)
	return gwproto.AuthReplyData{Success: true, Identity: identity, DeviceUUID: uuid}
}

// dialDataPort 响应 gateway 的 open_data_conn：从 agent.reg_url 取 hostname，
// 按 reg_url scheme 决定是否包 TLS：
//   - https/wss → tls.Dial（与 gateway --https 启用时的数据面 HTTPS listener 配对）
//   - http/ws/其他 → 明文 net.Dial（与 gateway 不传 --https 时的明文 listener 配对）
//
// register 阶段天然把 scheme 与 gateway 协议对齐（错配时 http.Post 当场失败），
// 所以此处按 scheme 决策等同于"和 gateway 实际协议对齐"。
// 写 conn_id + "\n"，把 conn 喂给 gatewayListener；失败回 Success=false
// 让 gateway 立即关 browser_conn（避免 10s 干等）。
//
// 超时拉到 10s 覆盖 TCP + TLS 握手 + 写 conn_id 的预算；超时分类：连接拒绝
// (ECONNREFUSED) 与 TLS 握手失败分开记日志，便于排查 gateway/agent 版本不匹配
// 或证书过期。hostname 是 IP 字面量时 InsecureSkipVerify=true 并显式 warn。
func dialDataPort(regURL, connID string, dataPort int) gwproto.DataConnAckData {
	u, err := url.Parse(regURL)
	if err != nil || u.Hostname() == "" {
		return gwproto.DataConnAckData{ConnID: connID, Success: false, Error: "reg_url 无效"}
	}
	hostname := u.Hostname()
	target := net.JoinHostPort(hostname, strconv.Itoa(dataPort))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	var conn net.Conn
	switch u.Scheme {
	case "https", "wss":
		isIP := net.ParseIP(hostname) != nil
		if isIP {
			chatlog("gwcli.dialDataPort: reg_url 主机为 IP，TLS 校验关闭；部署建议改用域名", "hostname", hostname)
		}
		conn, err = (&tls.Dialer{Config: &tls.Config{
			ServerName:         hostname,
			InsecureSkipVerify: isIP,
		}}).DialContext(ctx, "tcp", target)
	default:
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", target)
	}
	if err != nil {
		kind := "dial"
		if errors.Is(err, syscall.ECONNREFUSED) {
			kind = "connect_refused"
		} else if u.Scheme == "https" || u.Scheme == "wss" {
			// 仅在走 TLS 的路径里把 handshake 类错误归到 tls_handshake；
			// 明文路径一律归为通用 dial。
			// tls 库返回的 handshake 失败是 *tls.RecordHeaderError 或 url.Error wrapping；
			// 用字符串包含作为兜底分类。
			msg := err.Error()
			if strings.Contains(msg, "tls: ") || strings.Contains(msg, "handshake") || strings.Contains(msg, "certificate") || strings.Contains(msg, "x509") {
				kind = "tls_handshake"
			}
		}
		chatlog("gwcli.dialDataPort 失败", "kind", kind, "scheme", u.Scheme, "target", target, "err", err.Error())
		return gwproto.DataConnAckData{ConnID: connID, Success: false, Error: err.Error()}
	}
	if _, err := conn.Write([]byte(connID + "\n")); err != nil {
		_ = conn.Close()
		return gwproto.DataConnAckData{ConnID: connID, Success: false, Error: "写 conn_id 失败"}
	}
	// 异步喂 listener，不阻塞读循环。listener 缓冲 64，满了才阻塞。
	go func() { gwLn.conns <- conn }()
	return gwproto.DataConnAckData{ConnID: connID, Success: true}
}

// gwBounceURL 返回数据面弹回 gateway 登录页的地址（/?agent=本 agent 名）。
// 未注册到 gateway 或未配置 gateway URL 时返回空串，调用方应照常伺服页面。
func gwBounceURL() string {
	if selfAgentName == "" {
		return ""
	}
	gw := strings.TrimRight(getGwStatus().GatewayURL, "/")
	if gw == "" {
		return ""
	}
	return gw + "/?agent=" + url.QueryEscape(selfAgentName)
}

// bounceToGateway 数据面页面上发现会话无效时，把浏览器弹回 gateway 登录页。
// 返回 true 表示已处理（已 302）。
func bounceToGateway(w http.ResponseWriter, r *http.Request) bool {
	if !viaGateway(r) {
		return false
	}
	u := gwBounceURL()
	if u == "" {
		return false
	}
	http.Redirect(w, r, u, http.StatusFound)
	return true
}
