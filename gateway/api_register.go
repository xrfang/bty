package gateway

import (
	"database/sql"
	"encoding/base64"
	"net/http"
	"regexp"
	"sync"
	"time"

	"bty/internal/keyex"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

const handshakeTTL = 5 * time.Minute

var (
	hm             sync.Mutex
	handshakeStore = map[string]*handshakeState{}
	// agent 名的字符集上限由 cookie 名合法性决定：agent 名会拼成 device_<名>，
	// / 与非 ASCII 会让 http.SetCookie 静默不写响应头。
	agentNameRe = regexp.MustCompile(`^[\w.-]{3,32}$`)
)

type handshakeState struct {
	name       string
	gatewayURL string // 注册码内嵌的 gateway 对外地址，注册成功后随 verify 响应回传
	agentPub   []byte
	pair       *keyex.Pair
	created    time.Time
}

// deleteHandshake 删除指定握手记录。
func deleteHandshake(id string) {
	hm.Lock()
	defer hm.Unlock()
	delete(handshakeStore, id)
}

// sweepHandshakes 清理已过期的 handshake 记录。
// 防御纵深：init 鉴权挡住大部分 DoS 后此为兜底；防管理误操作或程序异常积累。
// 返回删除条数（仅测试/日志可用）。
func sweepHandshakes(now time.Time) int {
	cutoff := now.Add(-handshakeTTL)
	hm.Lock()
	defer hm.Unlock()
	removed := 0
	for id, hs := range handshakeStore {
		if hs.created.Before(cutoff) {
			delete(handshakeStore, id)
			removed++
		}
	}
	return removed
}

// sessionKey 根据握手状态计算 session key。
func (h *handshakeState) sessionKey() ([]byte, error) {
	shared, err := h.pair.SharedSecret(h.agentPub)
	if err != nil {
		return nil, err
	}
	return keyex.DeriveKey(shared)
}

// handleRegisterInit 处理 /api/register/init。
// 请求：{ reg_code, agent_pub }，agent_pub 为 base64 编码的 X25519 公钥。
// 响应：{ handshake_id, gateway_pub }，gateway_pub 为 base64 编码。
// 注册码由管理端签发，内含 agent 名称与过期时间，校验通过才建立握手。
func handleRegisterInit(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	code := arg.Get[string](a, "reg_code")
	agentPubB64 := arg.Get[string](a, "agent_pub")
	if code == "" || agentPubB64 == "" {
		return hap.Reply(http.StatusBadRequest).WithHelp("reg_code 和 agent_pub 不能为空")
	}
	payload, err := openRegCode(code, time.Now())
	if err != nil {
		return hap.Reply(http.StatusUnauthorized).WithHelp(err.Error())
	}

	agentPub, err := base64.RawURLEncoding.DecodeString(agentPubB64)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("agent_pub 必须是 base64 URL-safe 编码")
	}
	if len(agentPub) != 32 {
		return hap.Reply(http.StatusBadRequest).WithHelp("agent_pub 必须是 32 字节 X25519 公钥")
	}

	pair, err := keyex.Generate()
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	id := act.Ensure(keyex.GenerateAPIKey()).Get[string](0)
	hm.Lock()
	handshakeStore[id] = &handshakeState{
		name:       payload.Name,
		gatewayURL: payload.GatewayURL,
		agentPub:   agentPub,
		pair:       pair,
		created:    time.Now(),
	}
	hm.Unlock()

	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"handshake_id": id,
		"gateway_pub":  base64.RawURLEncoding.EncodeToString(pair.Public.Bytes()),
	})
}

// handleRegisterVerify 处理 /api/register/verify。
// 响应：{ name, gateway_url, apikey }，apikey 用 session key 加密（base64）；
// gateway_url 是注册码内嵌的 gateway 对外地址。
func handleRegisterVerify(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		id := arg.Get[string](a, "handshake_id")
		if id == "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("handshake_id 不能为空")
		}

		hm.Lock()
		hs, ok := handshakeStore[id]
		if !ok || time.Since(hs.created) > handshakeTTL {
			hm.Unlock()
			return hap.Reply(http.StatusBadRequest).WithHelp("handshake_id 无效或已过期")
		}
		hm.Unlock()

		sessionKey, err := hs.sessionKey()
		if err != nil {
			deleteHandshake(id)
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}

		apiKey, err := keyex.GenerateAPIKey()
		if err != nil {
			deleteHandshake(id)
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		hash := keyex.HashAPIKey(apiKey)
		now := time.Now().Unix()
		dbop.Exec(db, `INSERT INTO agents (name, key_hash, created, updated)
			VALUES (?, ?, ?, ?)
			ON CONFLICT(name) DO UPDATE SET
				key_hash=excluded.key_hash,
				updated=?`, hs.name, hash, now, now, now)

		// 首次注册分配数据面端口并落 DB；重复注册保持原端口不变。
		if _, err := allocateDataPort(db, hs.name); err != nil {
			deleteHandshake(id)
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}

		deleteHandshake(id)

		encryptedAPIKey, err := keyex.Encrypt(sessionKey, []byte(apiKey))
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}

		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"name":        hs.name,
			"gateway_url": hs.gatewayURL,
			"apikey":      base64.RawURLEncoding.EncodeToString(encryptedAPIKey),
		})
	}
}

// apiRegister 注册 /api/register/* 路由。
func apiRegister(db *sql.DB) {
	hap.Register(api.New("/api/register/init").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("reg_code").IsRequired().WithHelp("管理端签发的注册码（BTY1- 分组格式）"),
			param.New[string]("agent_pub").IsRequired().WithHelp("Agent X25519 公钥（base64 URL-safe）"),
		).WithActions(handleRegisterInit).WithHelp("凭注册码发起 ECDH 注册握手"),
	))

	hap.Register(api.New("/api/register/verify").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("handshake_id").IsRequired().WithHelp("握手 ID"),
		).WithActions(handleRegisterVerify(db)).WithHelp("完成握手并颁发 apikey"),
	))
}
