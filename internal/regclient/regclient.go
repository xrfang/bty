package regclient

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	"bty/internal/keyex"

	"go.xrfang.cn/act"
)

// urlFromRegCode 从注册码明文段解析 gateway 地址（BTY1-<b64(url)>.<密文>）。
func urlFromRegCode(code string) (string, error) {
	trimmed := strings.TrimSpace(code)
	if !strings.HasPrefix(trimmed, "BTY1-") {
		return "", errors.New("注册码格式不正确")
	}
	urlB64, _, ok := strings.Cut(strings.TrimPrefix(trimmed, "BTY1-"), ".")
	if !ok {
		return "", errors.New("注册码格式不正确")
	}
	gwURL, err := base64.RawURLEncoding.DecodeString(urlB64)
	if err != nil {
		return "", errors.New("注册码中的 gateway 地址无效")
	}
	u, err := url.Parse(string(gwURL))
	if err != nil || u.Scheme != "http" && u.Scheme != "https" {
		return "", errors.New("网关URL必须是HTTP/HTTPS")
	}
	return strings.TrimRight(string(gwURL), "/"), nil
}

// replyEnv 是 hap 的标准响应信封。
type replyEnv struct {
	Code int             `json:"code"`
	Mesg string          `json:"mesg"`
	Data json.RawMessage `json:"data"`
}

// post 向 gateway 发送 JSON POST 并解析 hap 信封，返回 data 字段。
func post(gatewayURL, path string, payload any) (json.RawMessage, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	resp, err := http.Post(gatewayURL+path, "application/json", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, fmt.Errorf("读取响应失败: %w", err)
	}
	var env replyEnv
	if err := json.Unmarshal(raw, &env); err != nil {
		// 非 JSON 响应（HTTP→HTTPS 跳转、404 页面等）直接透出便于排错。
		snippet := strings.TrimSpace(string(raw))
		if len(snippet) > 200 {
			snippet = snippet[:200] + "..."
		}
		if snippet == "" {
			return nil, errors.New("网关无响应")
		}
		return nil, errors.New(snippet)
	}
	if env.Code != http.StatusOK {
		if msg := strings.TrimSpace(string(env.Data)); env.Code == http.StatusInternalServerError && msg != "" {
			env.Mesg = msg
		}
		return nil, errors.New(env.Mesg)
	}
	return env.Data, nil
}

// Register 用管理端签发的注册码向 gateway 注册，完成 ECDH 握手并返回
// agent 名称、明文 apikey 与注册码内嵌的 gateway 地址。握手目标地址从
// 注册码明文段解析，注册码整串原样转发，由 gateway 校验。
func Register(regCode string) (name, apiKey, gwURL string, err error) {
	defer act.Catch(&err)
	gatewayURL := act.Ensure(urlFromRegCode(regCode)).Get[string](0)
	pair := act.Ensure(keyex.Generate()).Get[*keyex.Pair](0)
	irData := act.Ensure(post(gatewayURL, "/api/register/init", map[string]string{
		"reg_code":  regCode,
		"agent_pub": base64.RawURLEncoding.EncodeToString(pair.Public.Bytes()),
	})).Get[json.RawMessage](0)
	var ir struct {
		HandshakeID string `json:"handshake_id"`
		GatewayPub  string `json:"gateway_pub"`
	}
	act.Assert(json.Unmarshal(irData, &ir))
	gatewayPub := act.Ensure(base64.RawURLEncoding.DecodeString(ir.GatewayPub)).Get[[]byte](0)
	shared := act.Ensure(pair.SharedSecret(gatewayPub)).Get[[]byte](0)
	sessionKey := act.Ensure(keyex.DeriveKey(shared)).Get[[]byte](0)
	vrData := act.Ensure(post(gatewayURL, "/api/register/verify", map[string]string{
		"handshake_id": ir.HandshakeID,
	})).Get[json.RawMessage](0)
	var vr struct {
		Name       string `json:"name"`
		APIKey     string `json:"apikey"`
		GatewayURL string `json:"gateway_url"`
	}
	act.Assert(json.Unmarshal(vrData, &vr))
	encAPIKey := act.Ensure(base64.RawURLEncoding.DecodeString(vr.APIKey)).Get[[]byte](0)
	decAPIKey := act.Ensure(keyex.Decrypt(sessionKey, encAPIKey)).Get[[]byte](0)
	act.Assert(vr.Name != "")
	return vr.Name, string(decAPIKey), vr.GatewayURL, nil
}
