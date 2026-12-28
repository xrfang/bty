package gateway

import (
	"crypto/rand"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

// 测试用固定 instanceID，避免依赖 gateway 进程运行状态。
func init() {
	instanceID = "test-instance"
}

// 生成一段 base64 中同时含 '-' 与 '_' 的随机数据。
func randBytesWithBothSpecial(t *testing.T) []byte {
	t.Helper()
	for range 1000 {
		raw := make([]byte, 32)
		if _, err := rand.Read(raw); err != nil {
			t.Fatalf("rand.Read 失败: %v", err)
		}
		b64 := base64.RawURLEncoding.EncodeToString(raw)
		if strings.Contains(b64, "-") && strings.Contains(b64, "_") {
			return raw
		}
	}
	t.Fatal("未能生成含 '-' 与 '_' 的测试数据")
	return nil
}

// 核心用例：密文 base64 含 '-' 与 '_' 时，round-trip 必须无损。
func TestParseRegCodeKeepsBase64Chars(t *testing.T) {
	raw := randBytesWithBothSpecial(t)
	formatted := formatRegCode("https://gw.example.com", raw)
	gotURL, got, err := parseRegCode(formatted)
	if err != nil {
		t.Fatalf("parseRegCode 失败: %v", err)
	}
	if gotURL != "https://gw.example.com" {
		t.Fatalf("地址不一致: %q", gotURL)
	}
	if string(got) != string(raw) {
		t.Fatalf("round-trip 不一致: got %q want %q", got, raw)
	}
}

func TestFormatRegCodeGroups(t *testing.T) {
	raw := randBytesWithBothSpecial(t)
	formatted := formatRegCode("https://gw.example.com", raw)
	if !strings.HasPrefix(formatted, "BTY1-") {
		t.Fatalf("应保留 BTY1- 前缀: %s", formatted)
	}
	// 地址段与密文段去掉 '.' 后必须各自还原为合法 base64
	body := strings.TrimPrefix(formatted, "BTY1-")
	urlB64, ctB64, ok := strings.Cut(body, ".")
	if !ok {
		t.Fatalf("应包含地址与密文两段: %s", formatted)
	}
	if _, err := base64.RawURLEncoding.DecodeString(urlB64); err != nil {
		t.Fatalf("地址段不是合法 base64: %v", err)
	}
	if _, err := base64.RawURLEncoding.DecodeString(strings.ReplaceAll(ctB64, ".", "")); err != nil {
		t.Fatalf("密文段无法还原为合法 base64: %v", err)
	}
}

func TestIssueOpenRegCodeRoundTrip(t *testing.T) {
	now := time.Now()
	code, exp := issueRegCode("https://gw.example.com", "alpha", now)
	if !exp.After(now) {
		t.Fatalf("过期时间应晚于签发时间")
	}
	p, err := openRegCode(code, now)
	if err != nil {
		t.Fatalf("openRegCode 失败: %v", err)
	}
	if p.GatewayURL != "https://gw.example.com" || p.Name != "alpha" {
		t.Fatalf("内容不一致: %+v", p)
	}
}

func TestOpenRegCodeExpired(t *testing.T) {
	now := time.Now()
	code, _ := issueRegCode("https://gw.example.com", "alpha", now.Add(-regCodeTTL-time.Minute))
	if _, err := openRegCode(code, now); err == nil {
		t.Fatalf("过期注册码应被拒绝")
	}
}

func TestOpenRegCodeTampered(t *testing.T) {
	now := time.Now()
	code, _ := issueRegCode("https://gw.example.com", "alpha", now)
	// 篡改中间一个字符（末字符低位可能不参与解密，故不选末位）
	runes := []rune(code)
	mid := len(runes) / 2
	if runes[mid] == 'A' {
		runes[mid] = 'B'
	} else {
		runes[mid] = 'A'
	}
	if _, err := openRegCode(string(runes), now); err == nil {
		t.Fatalf("被篡改的注册码应被拒绝")
	}
}

func TestOpenRegCodeBadFormat(t *testing.T) {
	if _, err := openRegCode("XXXX-abc.def", time.Now()); err == nil {
		t.Fatalf("无 BTY1- 前缀应被拒绝")
	}
}
