package gateway

import (
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"net/http"
	"strconv"
	"strings"
	"time"

	"bty/internal/keyex"
	"bty/internal/ratelimit"

	"github.com/coder/websocket"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// shortAuthTTL 短授权窗口：敏感操作（签发注册码、删除 agent）要求 10 分钟内
// 验证过 OTP。滑动语义：每次成功 shortauth 都重新起算 10 分钟。
const shortAuthTTL = 10 * time.Minute

// shortAuthCookieName 短授权 cookie 名，与长授权 cookie 并存互不覆盖。
const shortAuthCookieName = "bty_admin_short"

// shortAuthLimiter 限制短授权验证频率，与登录限流同参数。
var shortAuthLimiter = ratelimit.New(time.Minute, 5)

// signShortToken 与 signAdminToken 同构，TTL 换成短授权窗口。
func signShortToken(now time.Time) string {
	exp := now.Add(shortAuthTTL).Unix()
	mac := hmac.New(sha256.New, []byte(otpSec))
	mac.Write([]byte(strconv.FormatInt(exp, 10)))
	return strconv.FormatInt(exp, 10) + "|" + hex.EncodeToString(mac.Sum(nil))
}

// verifyShortToken 校验短授权令牌：签名正确且未过窗口。
func verifyShortToken(token string, now time.Time) bool {
	if otpSec == "" {
		return false
	}
	msg, sig, ok := strings.Cut(token, "|")
	if !ok {
		return false
	}
	exp, err := strconv.ParseInt(msg, 10, 64)
	if err != nil || now.Unix() >= exp {
		return false
	}
	mac := hmac.New(sha256.New, []byte(otpSec))
	mac.Write([]byte(msg))
	return hmac.Equal([]byte(sig), []byte(hex.EncodeToString(mac.Sum(nil))))
}

// hasShortAuth 判断请求是否持有效短授权 cookie。
func hasShortAuth(r *http.Request) bool {
	c, err := r.Cookie(shortAuthCookieName)
	return err == nil && verifyShortToken(c.Value, time.Now())
}

// setShortAuthCookie 下发/刷新短授权 cookie。
func setShortAuthCookie(w http.ResponseWriter, now time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     shortAuthCookieName,
		Value:    signShortToken(now),
		Path:     "/",
		Secure:   useTLS,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(shortAuthTTL.Seconds()),
	})
}

// requireAdmin 统一鉴权检查；未授权时返回错误 reply，通过时返回 nil。
func requireAdmin(r *http.Request, short bool) hap.ReplySpec {
	if short {
		if hasShortAuth(r) {
			return nil
		}
	} else if isAdminRequest(r) {
		return nil
	}
	return hap.Reply(http.StatusUnauthorized).WithHelp("需要管理员授权")
}

// handleShortAuth 验证 OTP，签发/刷新 10 分钟短授权 cookie（滑动窗口）。
func handleShortAuth(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	ip := clientIP(r.RemoteAddr)
	if !shortAuthLimiter.Allow(ip) {
		return hap.Reply(http.StatusTooManyRequests).WithHelp("尝试过于频繁，请稍后再试")
	}
	if otpSec == "" {
		return hap.Reply(http.StatusInternalServerError).WithHelp("OTP secret 未配置")
	}
	code := arg.Get[string](a, "token")
	valid, err := totp.ValidateCustom(code, otpSec, time.Now(), totp.ValidateOpts{
		Period:    30,
		Skew:      1,
		Digits:    otp.DigitsSix,
		Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil || !valid {
		return hap.Reply(http.StatusUnauthorized).WithHelp("OTP 码校验失败")
	}
	shortAuthLimiter.Reset(ip)
	setShortAuthCookie(w, time.Now())
	return hap.Reply(http.StatusOK).WithData(map[string]any{"success": true})
}

// handleAdminAgentList 返回 agents 表全量 + 在线状态 + 上报版本。
func handleAdminAgentList(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, false); reply != nil {
			return reply
		}
		rows, err := db.Query(`SELECT name, data_port, version, created, updated FROM agents ORDER BY name`)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		defer rows.Close()

		agentsMu.RLock()
		online := map[string]time.Time{}
		for name, ac := range agents {
			online[name] = ac.connectedAt
		}
		agentsMu.RUnlock()

		items := []map[string]any{}
		for rows.Next() {
			var name string
			var version sql.NullString
			var dataPort sql.NullInt64
			var created, updated int64
			if err := rows.Scan(&name, &dataPort, &version, &created, &updated); err != nil {
				return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
			}
			item := map[string]any{
				"name":      name,
				"online":    false,
				"version":   version.String,
				"data_port": nil,
				"external":  dataPort.Valid && dataPort.Int64 < 0,
				"created":   created,
				"updated":   updated,
			}
			// data_port 归一化：0 等同于 NULL（均表示未分配端口），仅 >0 时返回该值。
			if dataPort.Valid && dataPort.Int64 != 0 {
				item["data_port"] = dataPort.Int64
			}
			if at, ok := online[name]; ok {
				item["online"] = true
				item["connected_at"] = at.Unix()
			}
			items = append(items, item)
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{"agents": items})
	}
}

// requestGatewayURL 从请求推导 gateway 对外地址（scheme + Host），写入注册码。
// 反代场景 Host 头即对外域名，与 buildDataRedirect 同一取舍。
func requestGatewayURL(r *http.Request) string {
	scheme := "http"
	if useTLS {
		scheme = "https"
	}
	return scheme + "://" + r.Host
}

// handleAdminIssueRegcode 签发注册码（短授权）。注册码只在本次响应中返回，
// 不落库、无再次拉取接口。
func handleAdminIssueRegcode(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if reply := requireAdmin(r, true); reply != nil {
		return reply
	}
	name := arg.Get[string](a, "name")
	if !agentNameRe.MatchString(name) {
		return hap.Reply(http.StatusBadRequest).WithHelp(`name 需匹配 ^[\w.-]{3,32}$`)
	}
	code, exp := issueRegCode(requestGatewayURL(r), name, time.Now())
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"regcode": code,
		"expires": exp.Unix(),
	})
}

// handleAdminDeleteAgent 删除 agent（短授权）：断开在线连接、停数据面
// listener、删 agents 行（data_port 记录随行删除，端口回池）。
func handleAdminDeleteAgent(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, true); reply != nil {
			return reply
		}
		name := arg.Get[string](a, "name")
		agentsMu.Lock()
		if ac, ok := agents[name]; ok {
			_ = ac.conn.Close(websocket.StatusGoingAway, "deleted")
			delete(agents, name)
		}
		agentsMu.Unlock()
		stopDataListener(name)
		res, err := db.Exec(`DELETE FROM agents WHERE name = ?`, name)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return hap.Reply(http.StatusNotFound).WithHelp("agent 不存在")
		}
		return hap.Reply(http.StatusOK)
	}
}

// handleAdminCreateExternalAgent 创建外部 agent（短授权）：生成 apikey（明文仅本次
// 响应返回，库中只存 key_hash），data_port 固定 -1 表示外部，version 存备注 memo。
func handleAdminCreateExternalAgent(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, true); reply != nil {
			return reply
		}
		name := arg.Get[string](a, "name")
		if !agentNameRe.MatchString(name) {
			return hap.Reply(http.StatusBadRequest).WithHelp(`name 需匹配 ^[\w.-]{3,32}$`)
		}
		memo := strings.TrimSpace(arg.Get[string](a, "memo"))
		if len([]rune(memo)) > 128 {
			return hap.Reply(http.StatusBadRequest).WithHelp("memo 不能超过 128 个字符")
		}
		var exists int
		err := db.QueryRow(`SELECT 1 FROM agents WHERE name = ?`, name).Scan(&exists)
		if err == nil {
			return hap.Reply(http.StatusConflict).WithHelp("agent 已存在")
		}
		if err != sql.ErrNoRows {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		apiKey, err := keyex.GenerateExternalAPIKey()
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		now := time.Now().Unix()
		_, err = db.Exec(`INSERT INTO agents (name, key_hash, data_port, version, created, updated) VALUES (?, ?, -1, ?, ?, ?)`,
			name, keyex.HashAPIKey(apiKey), memo, now, now)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"name":   name,
			"apikey": apiKey,
			"memo":   memo,
		})
	}
}

// handleAdminRekeyExternalAgent 重置外部 agent 的 apikey（短授权）：生成新 apikey 并
// 更新 key_hash，明文仅本次响应返回。仅 data_port < 0 的外部 agent 可重置。
func handleAdminRekeyExternalAgent(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, true); reply != nil {
			return reply
		}
		name := arg.Get[string](a, "name")
		var dataPort sql.NullInt64
		err := db.QueryRow(`SELECT data_port FROM agents WHERE name = ?`, name).Scan(&dataPort)
		if err == sql.ErrNoRows {
			return hap.Reply(http.StatusNotFound).WithHelp("agent 不存在")
		}
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		if !dataPort.Valid || dataPort.Int64 >= 0 {
			return hap.Reply(http.StatusBadRequest).WithHelp("仅外部 agent 支持重置密钥")
		}
		apiKey, err := keyex.GenerateExternalAPIKey()
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		_, err = db.Exec(`UPDATE agents SET key_hash = ?, updated = ? WHERE name = ?`,
			keyex.HashAPIKey(apiKey), time.Now().Unix(), name)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"name":   name,
			"apikey": apiKey,
		})
	}
}

// apiAdminAgents 注册管理面 agent API 路由。
func apiAdminAgents(db *sql.DB) {
	hap.Register(api.New("/api/admin/shortauth").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("token").IsRequired().WithHelp("6 位 TOTP 码"),
		).WithActions(handleShortAuth).WithHelp("验证 OTP，签发 10 分钟短授权（滑动刷新）"),
	))
	hap.Register(api.New("/api/admin/agents").WithHandlers(
		handler.GET().WithActions(handleAdminAgentList(db)).WithHelp("列出全部 agent 及在线状态（长授权）"),
		handler.DELETE().WithParams(
			param.New[string]("name").IsRequired().WithHelp("要删除的 agent 名称"),
		).WithActions(handleAdminDeleteAgent(db)).WithHelp("删除 agent 及其数据端口记录（短授权）"),
	))
	hap.Register(api.New("/api/admin/agents/external").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("外部 agent 名称"),
			param.New[string]("memo").WithHelp("备注（≤128 字符）"),
		).WithActions(handleAdminCreateExternalAgent(db)).WithHelp("创建外部 agent（短授权，apikey 仅本次返回）"),
	))
	hap.Register(api.New("/api/admin/agents/external/rekey").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("外部 agent 名称"),
		).WithActions(handleAdminRekeyExternalAgent(db)).WithHelp("重置外部 agent 密钥（短授权，apikey 仅本次返回）"),
	))
	hap.Register(api.New("/api/admin/regcode").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("name").IsRequired().WithHelp("要注册的 agent 名称"),
		).WithActions(handleAdminIssueRegcode).WithHelp("签发注册码（短授权，5 分钟有效）"),
	))
}
