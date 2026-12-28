package gateway

import (
	"bufio"
	"errors"
	"go.xrfang.cn/yal"
	"net"
	"net/http"
	"time"
)

// accesslog 独立日志文件，供 fail2ban 扫描与事后审计。
var accesslog = yal.NewLogger(yal.WithBaseName("access"))

// statusWriter 捕获 handler 写入的状态码。
type statusWriter struct {
	http.ResponseWriter
	status int
}

func (sw *statusWriter) WriteHeader(code int) {
	sw.status = code
	sw.ResponseWriter.WriteHeader(code)
}

// Hijack 透传底层连接，否则 WebSocket 升级因接口丢失而失败。
func (sw *statusWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := sw.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, errors.New("底层 ResponseWriter 不支持 Hijacker")
	}
	sw.status = http.StatusSwitchingProtocols
	return h.Hijack()
}

// accessLog 记录每个请求的 method、path、来源 IP、状态码与耗时。
// 只记 path 不含 query string，避免 URL 中的 token 泄露到日志。
// 套在链最外层，使 TLS 请求与明文 301 重定向都被记录。
func accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		accesslog("access",
			"method", r.Method,
			"path", r.URL.Path,
			"ip", clientIP(r.RemoteAddr),
			"status", sw.status,
			"elapsed_ms", time.Since(start).Milliseconds(),
		)
	})
}
