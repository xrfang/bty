// Package gateway 数据面转发实现：浏览器连接 + agent 反向拨号按 conn_id 配对，
// 双向字节流转发（io.Copy）。
//
// 每个 agent 一个数据面 TCP listener，同一 listener 上同时接收两类连接：
//   - browser_conn：浏览器 302 后连过来，首行是 HTTP 请求行
//   - data_conn：agent 收到 open_data_conn 信封后 dial 回来，首行是 conn_id + "\n"
//
// 配对契约：agent dial 成功后立即写 conn_id + "\n"，gateway 读首行查 pendingConns，
// 命中则视为 data_conn（与对应的 browser_conn 配对），未命中则视为 browser_conn
// （注册到 pendingConns，等待 data_conn 命中）。
//
// 关键实现细节：classifyConn 用 bufio.Reader 读首行，bufio 可能预读首行后的字节。
// 这些字节（HTTP 请求行剩余部分）必须透传到 bridge 起点，否则首个请求被吞。
// 通过 bufferedConn（重定向 Read 到 bufio.Reader）解决。
package gateway

import (
	"bufio"
	"context"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"uuid"

	"go.xrfang.cn/yal"
)

// 数据面加固常量：全局活跃 browser_conn 上限、header 读取上限、bridge 双向静默超时。
const (
	maxActiveBrowser  = 1000
	maxHeaderBytes    = 4096
	maxLineBytes      = 8 << 10 // 单行上限 8KB：防无换行超长行在 ReadString 中无界分配
	bridgeIdleTimeout = 15 * time.Minute
)

// activeBrowser 全局活跃 browser_conn 计数（含 pending 与 bridge 阶段），
// 进入 +1 / 生命周期结束 -1，上限 maxActiveBrowser。
var activeBrowser atomic.Int32

// pendingEntry 是一次配对的等待状态。同一 conn_id 全局唯一。
type pendingEntry struct {
	dataCh chan net.Conn
}

// pendingConns 全局配对表：conn_id -> *pendingEntry。
// 任何路径失败/超时都由 defer / 显式 delete 兜底清理。
var (
	pendingConnsMu sync.Mutex
	pendingConns   = map[string]*pendingEntry{}
)

// bufferedConn 把 net.Conn 的 Read 路径重定向到 bufio.Reader。
// 用于保证 bufio 已预读的首行后续字节不丢失。
type bufferedConn struct {
	net.Conn
	r io.Reader
}

func (c *bufferedConn) Read(p []byte) (int, error) {
	return c.r.Read(p)
}

func newBufferedConn(c net.Conn, r io.Reader) net.Conn {
	if r == nil {
		return c
	}
	return &bufferedConn{Conn: c, r: r}
}

// classifyConn 是数据面 listener accept 后的统一入口：
// 读首行，区分 data_conn（命中 pendingConns）和 browser_conn（未命中，注册并等待）。
// 两者都要把 bufio.Reader 透传到 bridge 起点，避免首行后字节丢失。
func classifyConn(c net.Conn, ac *agentConn) {
	br := bufio.NewReader(c)
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))

	line, ok := readLineLimited(br, maxLineBytes)
	rawLine := line // 含 \r\n，browser_conn 分支需要回填到 bufio 之前

	_ = c.SetReadDeadline(time.Time{})
	if !ok {
		_ = c.Close()
		return
	}
	line = strings.TrimRight(line, "\r\n")

	pendingConnsMu.Lock()
	entry, ok := pendingConns[line]
	if ok {
		delete(pendingConns, line)
	}
	pendingConnsMu.Unlock()

	if ok {
		// data_conn 分支：首行是 conn_id，丢弃；bufio 缓存里若有预读字节也交给 bridge
		dc := newBufferedConn(c, br)
		select {
		case entry.dataCh <- dc:
			// 已交付 pairBrowserConn
		default:
			// pairBrowserConn 已超时退出，关闭
			_ = dc.Close()
		}
		return
	}
	// browser_conn 分支：原样透传浏览器请求（Cookie 头不改写），不查 device 表。
	// 授权事实只在 agent 侧的 device 表里，gateway 无法本地判定，故入口不设闸门：
	// 未授权/过期由 agent 自行鉴权并返回 401，经数据面原样透传给浏览器。
	headers, ok := readRequestHeaders(c, br)
	if !ok {
		_ = c.Close()
		return
	}
	// TLS 终止后浏览器侧是 HTTPS，注入 proto 头供 agent 判定 cookie Secure flag
	// （agent 数据面是字节透传，r.TLS==nil，只能靠该头还原真实协议）。
	// readRequestHeaders 返回的块不含终止空行，注入后再补回。
	if useTLS {
		headers += "X-Forwarded-Proto: https\r\n"
	}
	headers += "\r\n"
	if activeBrowser.Add(1) > maxActiveBrowser {
		activeBrowser.Add(-1)
		_ = c.Close()
		return
	}
	// 首行 + headers 必须拼回 bufio.Reader 之前，bridge 才能向 agent 发出完整请求。
	reader := io.MultiReader(strings.NewReader(rawLine), strings.NewReader(headers), br)
	go pairBrowserConn(ac, c, reader, line)
}

// pairBrowserConn 为 browser_conn 生成 conn_id，通知 agent 拨号，等待配对后启动 bridge。
// reader 已把首行 + headers 拼回（MultiReader 包了 rawLine、headers 与 br 剩余字节），
func pairBrowserConn(ac *agentConn, browserRaw net.Conn, reader io.Reader, firstLine string) {
	// classifyConn 已计数，本 goroutine 覆盖 browser_conn 完整生命周期（pending + bridge）
	defer activeBrowser.Add(-1)
	connID := uuid.NewV4().String()
	bc := newBufferedConn(browserRaw, reader)

	entry := &pendingEntry{
		dataCh: make(chan net.Conn, 1),
	}

	pendingConnsMu.Lock()
	pendingConns[connID] = entry
	pendingConnsMu.Unlock()

	// 通知 agent 拨号（阻塞等 ack 或超时）
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	reply, err := ac.sendOpenDataConn(ctx, connID, ac.dataPort)
	if err != nil || reply == nil || !reply.Success {
		success := reply != nil && reply.Success
		yal.Log("gateway: open_data_conn 失败 conn_id={{conn_id}} first_line={{first_line}} err={{err}} success={{success}}",
			"conn_id", connID, "first_line", truncate(firstLine, 80), "err", err, "success", success)
		pendingConnsMu.Lock()
		delete(pendingConns, connID)
		pendingConnsMu.Unlock()
		_ = bc.Close()
		return
	}

	// 等配对
	select {
	case dc := <-entry.dataCh:
		pendingConnsMu.Lock()
		delete(pendingConns, connID)
		pendingConnsMu.Unlock()
		bridge(bc, dc)
	case <-ctx.Done():
		yal.Log("gateway: conn_id 配对超时 conn_id={{conn_id}} first_line={{first_line}}",
			"conn_id", connID, "first_line", truncate(firstLine, 80))
		pendingConnsMu.Lock()
		delete(pendingConns, connID)
		pendingConnsMu.Unlock()
		_ = bc.Close()
		// classifyConn 可能在 ctx.Done 之后才命中 map，但已被 delete，data_conn 会被它关闭
	}
}

// bridge 双向字节流转发，任一方向 EOF/err 即返回，双端都关。
//
// 防 DoS：双向静默超时 bridgeIdleTimeout 强制关闭挂死连接，回收 2 TCP + 2 goroutine。
// 任一方向读到字节即续期两方向的读 deadline（共享 lastActive 时间戳），单向静默
// 合法（SSE/长下载中途某方向无数据），不会误杀。写未设 deadline，buffered 写不会阻塞。
func bridge(c1, c2 net.Conn) {
	var lastActive atomic.Int64
	lastActive.Store(time.Now().UnixNano())

	pipe := func(dst, src net.Conn) {
		defer func() { _ = dst.Close() }()
		buf := make([]byte, 32*1024)
		for {
			_ = src.SetReadDeadline(time.Unix(0, lastActive.Load()).Add(bridgeIdleTimeout))
			n, err := src.Read(buf)
			if n > 0 {
				lastActive.Store(time.Now().UnixNano())
				if _, werr := dst.Write(buf[:n]); werr != nil {
					return
				}
			}
			if err != nil {
				return
			}
		}
	}

	done := make(chan struct{}, 2)
	go func() { pipe(c2, c1); done <- struct{}{} }()
	go func() { pipe(c1, c2); done <- struct{}{} }()
	<-done
	_ = c1.Close()
	_ = c2.Close()
}

// truncate 用于日志首行截断，避免恶意/异常首行淹没日志。
func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

// readLineLimited 读取一行（含 \n），行长超过 max 字节返回失败。
// 用 ReadSlice 逐段读取，避免 ReadString 对无换行超长行做无界分配。
func readLineLimited(br *bufio.Reader, max int) (string, bool) {
	var sb strings.Builder
	for {
		frag, err := br.ReadSlice('\n')
		sb.Write(frag)
		if sb.Len() > max {
			return "", false
		}
		if err == nil {
			return sb.String(), true
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		return "", false // EOF 或其他错误：不完整行
	}
}

// readRequestHeaders 读取 HTTP 请求头块（到空行为止），返回原始字节。
// 读期间保持 10s 读 deadline（防 slowloris：发合法首行后不发 header 无限期占用 goroutine），
// 总量超过 maxHeaderBytes 直接判定失败。失败时连接由调用方关闭。
func readRequestHeaders(c net.Conn, br *bufio.Reader) (string, bool) {
	_ = c.SetReadDeadline(time.Now().Add(10 * time.Second))
	defer func() { _ = c.SetReadDeadline(time.Time{}) }()

	var sb strings.Builder
	for {
		line, ok := readLineLimited(br, maxLineBytes)
		if !ok {
			return "", false
		}
		// 终止空行不写入返回值：调用方可能要在 header 块内追加注入头，补空行的
		// 责任交给调用方（否则追加内容会落到请求体里）。
		if line == "\r\n" || line == "\n" {
			return sb.String(), true
		}
		sb.WriteString(line)
		if sb.Len() > maxHeaderBytes {
			return "", false
		}
	}
}
