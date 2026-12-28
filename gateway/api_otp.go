package gateway

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"html/template"
	"image/png"
	"net/http"
	"net/url"

	"github.com/pquerna/otp"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

const otpPageTemplate = `<!DOCTYPE html>
<html lang="zh-CN">
<head>
<meta charset="UTF-8">
<meta name="viewport" content="width=device-width, initial-scale=1.0">
<title>{{.Issuer}}</title>
<style>
* { margin: 0; padding: 0; box-sizing: border-box; }
body {
	background: #ffffff;
	font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", Roboto, "Helvetica Neue", Arial, sans-serif;
	min-height: 100vh;
	display: flex;
	align-items: center;
	justify-content: center;
	padding: 24px;
}
.card {
	text-align: center;
	padding: 32px 28px;
	background: #ffffff;
	border-radius: 20px;
	box-shadow: 0 12px 40px rgba(0, 0, 0, 0.10);
}
.issuer {
	font-size: 22px;
	font-weight: 600;
	color: #1a1a1a;
	margin-bottom: 2px;
}
.account {
	font-size: 18px;
	color: #888888;
	margin-bottom: 16px;
}
.qr-wrap {
	width: 240px;
	height: 240px;
	margin: 0 auto;
	padding: 14px;
	background: #ffffff;
	border-radius: 12px;
	box-shadow: 0 4px 16px rgba(0, 0, 0, 0.06);
}
.qr-wrap img {
	display: block;
	width: 100%;
	height: 100%;
}
.hint {
	font-size: 14px;
	color: #999999;
	margin-top: 16px;
	line-height: 1.6;
}
</style>
</head>
<body>
<div class="card">
	<div class="issuer">{{.Issuer}}</div>
	<div class="account">{{.Account}}</div>
	<div class="qr-wrap">
		<img src="data:image/png;base64,{{.QR}}" alt="OTP QR Code">
	</div>
	<div class="hint">请用 Authenticator 扫描此二维码（用于 Agent 注册授权）</div>
</div>
</body>
</html>
`

var otpHTMLTemplate = template.Must(template.New("otp").Parse(otpPageTemplate))

func handleOTP(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	if uuid := arg.Get[string](a, "uuid"); uuid != instanceID {
		http.Error(w, http.StatusText(http.StatusNotFound), http.StatusNotFound)
		return nil
	}
	if otpSec == "" {
		return hap.Reply(http.StatusInternalServerError).WithHelp("OTP secret 未配置")
	}
	issuerEsc := url.PathEscape(otpIssuer)
	accountEsc := url.PathEscape(gwName)
	key, err := otp.NewKeyFromURL(fmt.Sprintf(
		"otpauth://totp/%s:%s?algorithm=SHA1\u0026digits=6\u0026issuer=%s\u0026period=30\u0026secret=%s",
		issuerEsc, accountEsc, issuerEsc, otpSec))
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}
	img, err := key.Image(256, 256)
	if err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	var pngBuf bytes.Buffer
	if err := png.Encode(&pngBuf, img); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	data := map[string]string{
		"Issuer":  otpIssuer,
		"Account": gwName,
		"QR":      base64.StdEncoding.EncodeToString(pngBuf.Bytes()),
	}
	var htmlBuf bytes.Buffer
	if err := otpHTMLTemplate.Execute(&htmlBuf, data); err != nil {
		return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	w.Write(htmlBuf.Bytes())
	return nil
}

func apiOTP() {
	hap.Register(api.New("/api/otp/{uuid}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("uuid").WithHelp("随机密钥"),
		).WithActions(handleOTP).WithHelp("获取Gateway OTP二维码"),
	))
}
