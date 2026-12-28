package gateway

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"bty/internal/ratelimit"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// otpSyncLimiter 限制 /api/otp-sync GET 的尝试频率：6 位 TOTP 空间小，
// 不限流会被公网爆破。每 IP 每分钟 5 次。
var otpSyncLimiter = ratelimit.New(time.Minute, 5)

// handleOTPSyncExport 源端导出：用当前有效 TOTP 码做门禁，返回 secret+account。
func handleOTPSyncExport(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	ip, _, _ := strings.Cut(r.RemoteAddr, ":")
	if !otpSyncLimiter.Allow(ip) {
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
	return hap.Reply(http.StatusOK).WithData(map[string]string{
		"secret":  otpSec,
		"account": gwName,
	})
}

// handleOTPSyncImport 目标端导入：凭源地址 + 当前 TOTP 码拉取 secret 并落库。
func handleOTPSyncImport(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		source := strings.TrimRight(strings.TrimSpace(arg.Get[string](a, "source")), "/")
		token := strings.TrimSpace(arg.Get[string](a, "token"))
		if source == "" || token == "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("source 和 token 不能为空")
		}
		u, err := url.Parse(source)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("source 必须是 http(s)://host:port 形式")
		}
		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Get(source + "/api/otp-sync?token=" + url.QueryEscape(token))
		if err != nil {
			return hap.Reply(http.StatusBadGateway).WithHelp("无法连接源 Gateway: " + err.Error())
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		if err != nil {
			return hap.Reply(http.StatusBadGateway).WithHelp("读取源 Gateway 响应失败: " + err.Error())
		}
		var hr struct {
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
			Mesg string         `json:"mesg"`
		}
		if err := json.Unmarshal(body, &hr); err != nil {
			return hap.Reply(http.StatusBadGateway).WithHelp("源 Gateway 响应格式异常")
		}
		if hr.Code != http.StatusOK {
			mesg := hr.Mesg
			if mesg == "" {
				mesg = fmt.Sprintf("源 Gateway 返回 code=%d", hr.Code)
			}
			return hap.Reply(http.StatusUnauthorized).WithHelp(mesg)
		}
		secret, _ := hr.Data["secret"].(string)
		account, _ := hr.Data["account"].(string)
		if secret == "" || account == "" {
			return hap.Reply(http.StatusBadGateway).WithHelp("源 Gateway 未返回有效的 secret/account")
		}
		if err := validateOTPAccount(account); err != nil {
			return hap.Reply(http.StatusBadGateway).WithHelp(err.Error())
		}
		saveOTPSecret(db, secret)
		saveOTPAccount(db, account)
		otpSec = secret
		gwName = account
		return hap.Reply(http.StatusOK).WithHelp("同步成功，请返回并刷新节点列表")
	}
}

// apiOTPSync 注册 OTP 同步路由。
func apiOTPSync(db *sql.DB) {
	hap.Register(api.New("/api/otp-sync").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("token").IsRequired().WithHelp("本机当前有效的 6 位 OTP 码"),
		).WithActions(handleOTPSyncExport).WithHelp("导出本机 OTP 配置（供其他 Gateway 同步）"),
		handler.POST().WithParams(
			param.New[string]("source").IsRequired().WithHelp("源 Gateway 地址（http(s)://host:port）"),
			param.New[string]("token").IsRequired().WithHelp("源 Gateway 当前有效的 6 位 OTP 码"),
		).WithActions(handleOTPSyncImport(db)).WithHelp("从已有 Gateway 同步 OTP 配置"),
	))
}
