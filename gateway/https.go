package gateway

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"bty/internal/certmgr"
	"go.xrfang.cn/yal"
)

// useTLS / tlsConfig / dataTLSConfig 记录 --https 启动状态，供 handler 层
// （buildDataRedirect 和 cookie Secure）以及数据面 listener 复用。零值表示明文模式。
//
// 注意：tlsConfig 被 http.Server（控制面）复用，NextProtos 含 h2 + http/1.1；
// dataTLSConfig 专供数据面 tls.Server 使用，只 advertise http/1.1。数据面
// classifyConn 按 HTTP/1.1 文本解析请求，若误协商到 h2 会读到 HTTP/2 前导
// （PRI * HTTP/2.0）而找不到 cookie，直接关闭连接。两者 GetCertificate 共用
// certmagic hook，tls.Config 是只读状态容器，可安全复用。
var (
	useTLS        bool
	tlsConfig     *tls.Config
	dataTLSConfig *tls.Config
)

// initHTTPS 根据 --https 决定是否启用 HTTPS。如果启用，初始化 certmagic 并
// 校验证书：仅当证书不存在或已过期（rc=1）时 fail-fast 退出（无法服务 TLS），
// 避免 listener 起来后每个连接握手失败；快过期（rc=2）放行，由 watchCert 触发续期。
//
// 调用方：cmd_gateway.Handler，在 srv.ListenAndServe* 之前完成。证书目录
// 由 setup 阶段创建并 chown 给非 root 运行用户。
func initHTTPS(workDir, https string) error {
	if https == "" {
		return nil
	}
	certsDir := filepath.Join(workDir, "certs")
	cm := &certmgr.CertManager{Domain: https, Store: certsDir}
	if err := cm.Init(); err != nil {
		return fmt.Errorf("gateway: certmgr init failed: %w", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	// 证书不存在或已过期（rc=1）时 fail-fast：无法服务 TLS，由 systemd 重启
	// 触发 root 阶段重新申请；快过期（rc=2）或检查错误（rc=-1）放行，交给
	// watchCert 在 0-6 点窗口退出触发续期。
	if rc := cm.CheckCert(ctx); rc == 1 {
		return fmt.Errorf("gateway: cert 不存在或已过期 (rc=%d)。root 阶段是否执行过 `bty gateway --https %s ...`？", rc, https)
	}
	useTLS = true
	tlsConfig = cm.TLSConfig()
	go watchCert(cm)
	dataTLSConfig = tlsConfig.Clone()
	dataTLSConfig.NextProtos = []string{"http/1.1"}
	return nil
}

// watchCert 每小时巡检 cert。rc=1（不存在/过期）100% 退出；rc=2（168 小时内
// 过期）仅在 0-6 点窗口退出，由 systemd 重启触发 root 阶段重新申请，其余时段
// 继续服务，最小化对在线连接的影响。
//
// 退出进程会一并断掉控制面 WS 和所有数据面 listener；浏览器正在传输的大文件
// 会直接断。可接受（7 天续期窗口，频率极低），但退出前打明确日志便于运维识别。
func watchCert(cm *certmgr.CertManager) {
	check := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		rc := cm.CheckCert(ctx)
		cancel()
		switch rc {
		case 1:
			yal.Log("gateway: cert 不存在或已过期 rc={{rc}}，进程退出由 systemd 重启触发证书更新", "rc", rc)
			os.Exit(1)
		case 2:
			if h := time.Now().Hour(); h <= 6 {
				yal.Log("gateway: cert 将在 168 小时内过期，0-6 点窗口退出由 systemd 重启触发证书更新", "rc", rc)
				os.Exit(1)
			}
		}
	}
	check() // 启动时立即检查一次，避免错过当天 0-6 点窗口
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for range ticker.C {
		check()
	}
}

// sniffListener 让单端口同时服务 TLS 与明文 HTTP。Accept 后 peek 1 字节：
// 0x16 视为 TLS handshake，包成 *tls.Conn 给 http.Server 走标准流程；
// 其它视为明文 HTTP，包成带 plaintext 标记的 peekConn，由 redirectPlaintext
// 返回 301 跳转到 https://。浏览器输错 scheme 时自动升级到 HTTPS，用户无需
// 省略端口、网关也无需再占 80。Peek 设短 deadline 防慢速连接耗资源。
type sniffListener struct {
	net.Listener
	tlsConfig *tls.Config
}

// plaintextCtx 是 ConnContext 写入的明文标记 key，避免与外部 string/int key 冲突。
type plaintextCtx struct{}

// peekConn 把 Accept 时 peek 的字节放回 Read 流前，并携带 plaintext 标记供
// ConnContext 识别。Read 行为对 tls.Server 与 http.Server 透明：先吐缓存字节，
// 再走底层 Conn。
type peekConn struct {
	net.Conn
	buf       []byte
	plaintext bool
}

func (c *peekConn) Read(b []byte) (int, error) {
	if len(c.buf) > 0 {
		n := copy(b, c.buf)
		c.buf = c.buf[n:]
		return n, nil
	}
	return c.Conn.Read(b)
}

func (l *sniffListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	var b [1]byte
	n, _ := c.Read(b[:])
	_ = c.SetReadDeadline(time.Time{})
	if n == 0 {
		_ = c.Close()
		return l.Accept()
	}
	sc := &peekConn{Conn: c, buf: b[:n]}
	if b[0] == 0x16 {
		return tls.Server(sc, l.tlsConfig), nil
	}
	sc.plaintext = true
	return sc, nil
}

// redirectPlaintext 检测连接是否为明文 HTTP，是则直接 301 跳转到 https://，
// 跳过业务处理。r.Host 由浏览器在 Host 头中原样带上端口（例如 host:8443），
// 无需在 gateway 侧补默认 443；r.URL.RequestURI() 保留原始 path + query。
// 套在 sec.Middleware 外层：明文连接不发安全头（301 已自洽），TLS 连接仍走
// 完整安全头链。
func redirectPlaintext(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if v, _ := r.Context().Value(plaintextCtx{}).(bool); v {
			w.Header().Set("Location", "https://"+r.Host+r.URL.RequestURI())
			w.WriteHeader(http.StatusMovedPermanently)
			return
		}
		next.ServeHTTP(w, r)
	})
}
