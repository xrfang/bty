package gateway

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"bty/internal/keyex"
)

// regCodeTTL 注册码有效期：签发后 5 分钟硬性失效，无论是否被使用。
const regCodeTTL = 5 * time.Minute

// regCodePayload 是注册码加密前的明文。
// 自包含 gateway 地址，agent 端整串粘贴即可完成注册。
type regCodePayload struct {
	GatewayURL string `json:"gw"`
	Name       string `json:"name"`
	Exp        int64  `json:"exp"` // 过期 Unix 秒
}

// regCodeKey 从 instance-id 派生注册码加密密钥。
// instance-id 是 gateway 启动时随机生成的运行身份，对用户全程隐形。
func regCodeKey() []byte {
	sum := sha256.Sum256([]byte("bty-regcode:" + instanceID))
	return sum[:]
}

// formatRegCode 把明文 gateway 地址与密文编排成可视化形式：
// BTY1-<b64(gwURL)>.<密文按4字符分组>。地址必须明文携带，agent 端无密钥
// 无法从密文中解出，需靠它得知握手目标；密文内的 gw 字段用于一致性校验。
func formatRegCode(gatewayURL string, ciphertext []byte) string {
	var sb strings.Builder
	sb.WriteString("BTY1-")
	sb.WriteString(base64.RawURLEncoding.EncodeToString([]byte(gatewayURL)))
	sb.WriteByte('.')
	b64 := base64.RawURLEncoding.EncodeToString(ciphertext)
	for i := 0; i < len(b64); i += 4 {
		if i > 0 {
			sb.WriteByte('.')
		}
		end := min(i+4, len(b64))
		sb.WriteString(b64[i:end])
	}
	return sb.String()
}

// parseRegCode 还原注册码：返回明文 gateway 地址与密文字节。
func parseRegCode(code string) (string, []byte, error) {
	trimmed := strings.TrimSpace(code)
	if !strings.HasPrefix(trimmed, "BTY1-") {
		return "", nil, errors.New("注册码格式不正确")
	}
	body := strings.TrimPrefix(trimmed, "BTY1-")
	urlB64, ctB64, ok := strings.Cut(body, ".")
	if !ok {
		return "", nil, errors.New("注册码格式不正确")
	}
	gwURL, err := base64.RawURLEncoding.DecodeString(urlB64)
	if err != nil {
		return "", nil, errors.New("注册码中的 gateway 地址无效")
	}
	ct, err := base64.RawURLEncoding.DecodeString(strings.ReplaceAll(ctB64, ".", ""))
	if err != nil {
		return "", nil, errors.New("注册码格式不正确")
	}
	return string(gwURL), ct, nil
}

// issueRegCode 为指定 agent 名称签发注册码。
// 返回可视化注册码字符串与过期时间。
func issueRegCode(gatewayURL, name string, now time.Time) (string, time.Time) {
	exp := now.Add(regCodeTTL)
	plain, _ := json.Marshal(regCodePayload{GatewayURL: gatewayURL, Name: name, Exp: exp.Unix()})
	ct, err := keyex.Encrypt(regCodeKey(), plain)
	if err != nil {
		// keyex.Encrypt 对固定长度输入不会失败；失败属程序错误，直接 panic 由 hap 兜底。
		panic(fmt.Sprintf("签发注册码失败: %v", err))
	}
	return formatRegCode(gatewayURL, ct), exp
}

// openRegCode 解析并校验注册码，返回其中的 agent 名称与 gateway 地址。
// 过期（硬性失效）或被篡改一律拒绝。
func openRegCode(code string, now time.Time) (regCodePayload, error) {
	var p regCodePayload
	plainURL, ct, err := parseRegCode(code)
	if err != nil {
		return p, err
	}
	plain, err := keyex.Decrypt(regCodeKey(), ct)
	if err != nil {
		return p, errors.New("注册码无效或已被篡改")
	}
	if err := json.Unmarshal(plain, &p); err != nil {
		return p, errors.New("注册码内容无效")
	}
	if now.Unix() >= p.Exp {
		return p, errors.New("注册码已过期")
	}
	if plainURL != p.GatewayURL {
		return p, errors.New("注册码与 gateway 地址不一致")
	}
	if !agentNameRe.MatchString(p.Name) {
		return p, errors.New("注册码中的 agent 名称不合法")
	}
	return p, nil
}
