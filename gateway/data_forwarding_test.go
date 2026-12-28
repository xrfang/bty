package gateway

import (
	"bufio"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// readRequestHeaders 必须返回不含终止空行的 header 块：调用方注入
// X-Forwarded-Proto 后补回空行，注入头才能落在 header 块内而非请求体。
func TestReadRequestHeadersStripsFinalBlankLine(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	go func() {
		_, _ = c1.Write([]byte("POST /api/login HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n{}"))
	}()
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	headers, ok := readRequestHeaders(c2, bufio.NewReader(c2))
	if !ok {
		t.Fatal("readRequestHeaders 失败")
	}
	want := "POST /api/login HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n"
	if headers != want {
		t.Fatalf("header 块应以最后一个头行结尾、不含空行：\n%q\nwant:\n%q", headers, want)
	}
}

// 复现 classifyConn 的拼接方式（headers + 注入头 + 空行 + 剩余字节），
// 用 http.ReadRequest 验证注入的 X-Forwarded-Proto 落在 header 块内、请求体不被污染。
func TestForwardedProtoInjectionStaysInHeaderBlock(t *testing.T) {
	body := "{}"
	clientReq := "POST /api/login HTTP/1.1\r\nHost: x\r\nContent-Length: 2\r\n\r\n" + body

	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	go func() {
		_, _ = c1.Write([]byte(clientReq))
	}()
	_ = c2.SetReadDeadline(time.Now().Add(2 * time.Second))
	br := bufio.NewReader(c2)
	headers, ok := readRequestHeaders(c2, br)
	if !ok {
		t.Fatal("readRequestHeaders 失败")
	}

	// 模拟 classifyConn 注入并补回空行
	useTLS := true
	if useTLS {
		headers += "X-Forwarded-Proto: https\r\n"
	}
	headers += "\r\n"

	// readRequestHeaders 返回值已含首行，直接拼接即可
	reader := io.MultiReader(strings.NewReader(headers), br)
	req, err := http.ReadRequest(bufio.NewReader(reader))
	if err != nil {
		t.Fatalf("解析拼接后的请求失败: %v", err)
	}
	if got := req.Header.Get("X-Forwarded-Proto"); got != "https" {
		t.Fatalf("X-Forwarded-Proto 应为 https，实际 %q", got)
	}
	b, err := io.ReadAll(req.Body)
	if err != nil {
		t.Fatalf("读 body 失败: %v", err)
	}
	if string(b) != body {
		t.Fatalf("请求体被污染：got %q want %q", b, body)
	}
}
