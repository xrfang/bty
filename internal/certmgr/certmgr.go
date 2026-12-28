// Package certmgr 封装 certmagic 的 ACME 证书自动签发 / 缓存 / 续期逻辑，
// 为 gateway 控制面与数据面提供统一的 *tls.Config。Step C 把它从 serve 挪到
// internal 下，是因为 gateway 才是当前的 https 角色，serve 已移除 https 分支。
package certmgr

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/caddyserver/certmagic"
	"go.xrfang.cn/act"
)

type CertManager struct {
	Domain string
	Store  string
	cfg    *certmagic.Config
}

// Init 只做配置准备（certmagic 内存对象 + 文件存储 + ACME issuer），
// 不主动签发证书。root 模式下用 EnsureCert 触发首次/续期申请，
// 非 root 进程（gateway 服务进程）只调用 Init 即可——证书已在 root 阶段落盘。
func (cm *CertManager) Init() (err error) {
	defer act.Catch(&err)
	act.Assert(cm.Domain != "", "certmgr: domain is required")
	act.Assert(filepath.IsAbs(cm.Store), "certmgr: store must be absolute dir")
	if err := os.MkdirAll(cm.Store, 0o700); err != nil {
		return fmt.Errorf("certmgr: failed to create store: %w", err)
	}
	cm.cfg = certmagic.NewDefault()
	cm.cfg.Storage = &certmagic.FileStorage{Path: cm.Store}
	cm.cfg.Issuers = []certmagic.Issuer{certmagic.NewACMEIssuer(cm.cfg, certmagic.ACMEIssuer{
		Email: "acme@" + cm.Domain, CA: certmagic.LetsEncryptProductionCA})}
	return nil
}

// TLSConfig 返回一个可同时给控制面 http.Server 和数据面 tls.NewListener
// 复用的 *tls.Config。NextProtos 必须显式列出 "h2" + "http/1.1"，否则
// net/http 无法协商到 HTTP/2 或 HTTP/1.1（certmagic 默认 NextProtos
// 只有 acme-tls/1，是给证书签发时的 TLS-ALPN challenge 用的，不足以服务 HTTP）；
// WebSocket 升级走 HTTP/1.1，因此 "http/1.1" 必含。acme-tls/1 保留，
// 避免 runtime 偶发续期无法完成 TLS-ALPN challenge。
//
// tls.Config 是只读状态容器，GetCertificate hook 每次握手时调用，本身可重入，
// 同一 *tls.Config 同时挂多个 listener 安全。运行时懒签/自动续期由 certmagic 内部完成。
func (cm *CertManager) TLSConfig() *tls.Config {
	act.Assert(cm.cfg != nil, "certmgr: Init 未调用")
	return &tls.Config{
		GetCertificate: cm.cfg.GetCertificate,
		NextProtos:     []string{"h2", "http/1.1", "acme-tls/1"},
		MinVersion:     tls.VersionTLS12,
	}
}

// CheckCert 巡检：返回 0 = 正常；1 = 不存在或已过期；2 = 将在 168 小时内过期；-1 = 检查错误。
func (cm *CertManager) CheckCert(ctx context.Context) (rc int) {
	defer time.Sleep(time.Second) // log flush：调用方可能紧接着 os.Exit
	cert, err := cm.cfg.CacheManagedCertificate(ctx, cm.Domain)
	if err != nil {
		// storage 无该域名资源（ErrNotExist）视为"不存在"归入 rc=1；
		// 其余错误（IO/解析等）保持 -1
		if errors.Is(err, fs.ErrNotExist) {
			act.Log("certmgr.CheckCert: no cached certificate")
			return 1
		}
		act.Log("certmgr.CheckCert: %v", err)
		return -1
	}
	if cert.Leaf == nil || cert.Expired() {
		act.Log("certmgr.CheckCert: certificate expired or unparsed")
		return 1
	}
	if time.Until(cert.Leaf.NotAfter) < 168*time.Hour {
		act.Log("certmgr.CheckCert: certificate expires within 168h")
		return 2
	}
	return 0
}

// EnsureCert 确保证书存在且有效。
//
//	cached=true,  err=nil  -> 复用了存储中已存在的有效证书
//	cached=false, err=nil  -> 本次新申请成功
//	cached=*,     err!=nil -> 失败
func (cm *CertManager) EnsureCert(ctx context.Context) (cached bool, err error) {
	if cm.CheckCert(ctx) == 0 {
		return true, nil
	}
	if err := cm.cfg.ObtainCertSync(ctx, cm.Domain); err != nil {
		return false, fmt.Errorf("certmgr: obtain %q failed: %w", cm.Domain, err)
	}
	if _, err := cm.cfg.CacheManagedCertificate(ctx, cm.Domain); err != nil {
		return false, fmt.Errorf("certmgr: cache %q after obtain failed: %w", cm.Domain, err)
	}
	return false, nil
}
