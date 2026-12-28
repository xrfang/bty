package gateway

import (
	"database/sql"
	"fmt"
	"regexp"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

const (
	cfgOTPSecret  = "gateway.otp.secret"
	cfgOTPAccount = "gateway.otp.account"
	otpIssuer     = "Bot.any Gateway"
)

var accountNameRe = regexp.MustCompile(`^[a-zA-Z0-9_.-]{1,32}$`)

// loadOTPSecret 从 DB 读 gateway.otp.secret；不存在返回 ""。
func loadOTPSecret(db *sql.DB) (secret string) {
	row := db.QueryRow("SELECT val FROM config WHERE key=?", cfgOTPSecret)
	row.Scan(&secret)
	return
}

// saveOTPSecret 写入或覆盖 gateway.otp.secret。
func saveOTPSecret(db *sql.DB, secret string) {
	dbop.Exec(db, `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, cfgOTPSecret, secret)
}

// loadOTPAccount 从 DB 读 gateway.otp.account；不存在返回 ""。
func loadOTPAccount(db *sql.DB) (account string) {
	row := db.QueryRow("SELECT val FROM config WHERE key=?", cfgOTPAccount)
	row.Scan(&account)
	return
}

// saveOTPAccount 写入或覆盖 gateway.otp.account。
func saveOTPAccount(db *sql.DB, account string) {
	dbop.Exec(db, `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, cfgOTPAccount, account)
}

// validateOTPAccount 校验 account name 格式。
func validateOTPAccount(account string) error {
	if !accountNameRe.MatchString(account) {
		return fmt.Errorf("account name 只能包含大小写字母、数字、_、-、.，长度 1-32")
	}
	return nil
}

// generateOTP 生成新 TOTP key，返回 base32 secret。
func generateOTP(account string) string {
	return act.Ensure(totp.Generate(totp.GenerateOpts{
		Issuer:      otpIssuer,
		AccountName: account,
		Period:      30,
		Digits:      otp.DigitsSix,
		Algorithm:   otp.AlgorithmSHA1,
	})).Get[*otp.Key](0).Secret()
}
