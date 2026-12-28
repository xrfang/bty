package serve

import (
	"bufio"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// searchCacheFileName 是会话搜索缓存文件名，位于会话目录、与 history.jsonl 同级。
const searchCacheFileName = "search.txt"

// searchCacheRow 是缓存正文的一行：role 为 user/assistant，content 为折叠换行/制表后的文本。
type searchCacheRow struct {
	Role    string
	Content string
}

// searchCachePath 返回某会话的搜索缓存路径。
func searchCachePath(login string, sid string) string {
	return filepath.Join(SessionDir(login, sid), searchCacheFileName)
}

// foldSearchLine 把 \r、\n、\t 折叠为空格，保证一条记录只占一行且字段可用制表符分隔。
func foldSearchLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(s)
}

// formatSearchCacheHeader 生成缓存头行："#\t<jsonl 字节数>\t<updated unix 秒>\t<title>"。
func formatSearchCacheHeader(version, updated int64, title string) string {
	return "#\t" + strconv.FormatInt(version, 10) + "\t" + strconv.FormatInt(updated, 10) + "\t" + foldSearchLine(title)
}

// parseSearchCacheHeader 解析缓存头行；title 是末字段，可含分隔符残留之外的任意文本。
func parseSearchCacheHeader(line string) (version, updated int64, title string, ok bool) {
	parts := strings.SplitN(strings.TrimRight(line, "\r\n"), "\t", 4)
	if len(parts) != 4 || parts[0] != "#" {
		return 0, 0, "", false
	}
	v, err := strconv.ParseInt(parts[1], 10, 64)
	if err != nil {
		return 0, 0, "", false
	}
	u, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil {
		return 0, 0, "", false
	}
	return v, u, parts[3], true
}

// readSearchCacheHeader 只读缓存的头行。文件缺失或头行非法均返回 ok=false。
func readSearchCacheHeader(path string) (version, updated int64, title string, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, 0, "", false
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil && line == "" {
		return 0, 0, "", false
	}
	return parseSearchCacheHeader(line)
}

// writeSearchCache 写 tmp 后 rename 原子替换缓存文件。
func writeSearchCache(login, sid, title string, updated int64, version int64, rows []searchCacheRow) error {
	path := searchCachePath(login, sid)
	var sb strings.Builder
	sb.WriteString(formatSearchCacheHeader(version, updated, title))
	sb.WriteString("\n")
	for _, r := range rows {
		sb.WriteString(r.Role)
		sb.WriteString("\t")
		sb.WriteString(foldSearchLine(r.Content))
		sb.WriteString("\n")
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(sb.String()), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// extractSearchCacheRows 从会话历史提取可搜正文行。
// 口径与旧 buildSearchDocs 一致：跳过 origin 非空消息、非 user/assistant 角色，
// user 消息剥离 system-context，去空白后为空则丢弃。
func extractSearchCacheRows(uid uint64, sid string) ([]searchCacheRow, error) {
	hs, err := newHistorySession(uid, sid)
	if err != nil {
		return nil, err
	}
	msgs, err := hs.Load()
	if err != nil {
		return nil, err
	}
	var rows []searchCacheRow
	for _, m := range msgs {
		if m.Origin != "" {
			continue
		}
		if m.Role != "user" && m.Role != "assistant" {
			continue
		}
		text := messageText(m)
		if m.Role == "user" {
			text = stripSystemContext(text)
		}
		if text = strings.TrimSpace(text); text == "" {
			continue
		}
		rows = append(rows, searchCacheRow{Role: m.Role, Content: text})
	}
	return rows, nil
}

// refreshSearchCache 按库中元数据与会话历史刷新单个会话的搜索缓存。
// origin 非空的会话不生成缓存，残留缓存直接删除；缓存头 version 与 history.jsonl 字节数
// 一致时视为最新、跳过重写。
func refreshSearchCache(uid uint64, sid string) error {
	rec := dbop.QueryRow(cf.DB(), `SELECT title,updated,origin FROM sessions WHERE id=?`, sid)
	if rec == nil {
		return nil
	}
	login := LoginOf(uid)
	path := searchCachePath(login, sid)
	if rec.Str("origin") != "" {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	// history.jsonl 尚未生成（空会话）时按空历史处理，保证纯标题可搜。
	st, err := os.Stat(filepath.Join(SessionDir(login, sid), "history.jsonl"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	var size int64
	if err == nil {
		size = st.Size()
	}
	if v, _, _, ok := readSearchCacheHeader(path); ok && v == size {
		return nil
	}
	var rows []searchCacheRow
	if size > 0 {
		rows, err = extractSearchCacheRows(uid, sid)
		if err != nil {
			return err
		}
	}
	return writeSearchCache(login, sid, rec.Str("title"), rec.Int("updated"), size, rows)
}

// searchRefreshReq 是维护 goroutine 的即时刷新请求。
type searchRefreshReq struct {
	uid uint64
	sid string
}

const (
	searchRefreshQueueSize  = 256
	searchReconcileInterval = 10 * time.Minute
)

var (
	searchRefreshCh = make(chan searchRefreshReq, searchRefreshQueueSize)
	searchMaintOnce sync.Once
)

// signalSearchRefresh 非阻塞投递刷新信号；队列满则丢弃，由周期 reconcile 补漏。
func signalSearchRefresh(uid uint64, sid string) {
	select {
	case searchRefreshCh <- searchRefreshReq{uid: uid, sid: sid}:
	default:
	}
}

// startSearchMaintenance 启动唯一的搜索缓存维护 goroutine（幂等）。
func startSearchMaintenance() {
	searchMaintOnce.Do(func() { go searchMaintenanceLoop() })
}

// searchMaintenanceLoop 串行执行刷新与巡检（单写者，天然无并发写）。
func searchMaintenanceLoop() {
	reconcileSearchCache()
	ticker := time.NewTicker(searchReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case req := <-searchRefreshCh:
			if err := refreshSearchCache(req.uid, req.sid); err != nil {
				logSearchMaint("刷新失败", req.sid, err)
			}
		case <-ticker.C:
			reconcileSearchCache()
		}
	}
}

// reconcileSearchCache 巡检近 30 天会话，刷新缺失或过期的搜索缓存。
func reconcileSearchCache() {
	db := cf.DB()
	if db == nil {
		return
	}
	cutoff := time.Now().Unix() - 30*24*3600
	rows := dbop.FetchRows(dbop.Query(db,
		`SELECT id,user_id FROM sessions WHERE origin='' AND updated>=?`,
		cutoff))
	for _, r := range rows {
		if err := refreshSearchCache(r.Uint("user_id"), r.Str("id")); err != nil {
			logSearchMaint("巡检刷新失败", r.Str("id"), err)
		}
	}
}

// logSearchMaint 记录维护日志；chatlog 未初始化时静默跳过。
func logSearchMaint(mesg, sid string, err error) {
	if chatlog != nil {
		chatlog(mesg, "sid", sid, "err", err.Error())
	}
}
