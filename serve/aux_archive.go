package serve

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.xrfang.cn/openai"
)

// archiveSession 是归档列表里的单个会话条目（id + 标题）。
type archiveSession struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

// archiveDay 是一个归档日期分组：已打包（.tar.gz）或未打包（目录）。
type archiveDay struct {
	Date     string           `json:"date"`
	Packed   bool             `json:"packed"`
	Sessions []archiveSession `json:"sessions"`
}

// archiveStat 是归档页的统计卡数据。
type archiveStat struct {
	SpanDays int   `json:"span_days"`
	Days     int   `json:"days"`
	Sessions int   `json:"sessions"`
	Bytes    int64 `json:"bytes"`
}

// archiveTitleMaxRunes 首条 user 消息回退标题的最大 rune 数（超出截断补 …）。
const archiveTitleMaxRunes = 40

// archiveCacheTTL 归档扫描结果的内存缓存有效期。
const archiveCacheTTL = 5 * time.Minute

// archiveCacheEntry 是缓存项：扫描结果 + 统计 + 构建时间。
type archiveCacheEntry struct {
	days    []archiveDay
	stat    archiveStat
	builtAt time.Time
}

// archiveCache 按 login 缓存归档扫描结果。
var archiveCache sync.Map // map[string]*archiveCacheEntry

// archiveRoot 返回用户的归档根目录：<workDir>/archive/<login>。
func archiveRoot(login string) string {
	return dataDir(login, nil)
}

// archiveScan 以文件系统清点为事实源扫描用户的归档目录，返回按日期倒序的分组。
// 索引库可用时用其缓存标题与 size：缺行或形态/size 不符则现场扫一天并回填；
// 索引里有而目录无的日期删掉其索引行。索引不可用时退化为纯文件扫描。
// 容错：单条目读取失败跳过，不 panic。
func archiveScan(login string) []archiveDay {
	return archiveScanEx(login, false)
}

// archiveScanEx 是 archiveScan 的内部实现；full=true 时对未打包日做全量重扫并整体替换会话行
// （不复用 DB 已有标题），供后台对账使用；false 时为读路径的增量对账。
func archiveScanEx(login string, full bool) []archiveDay {
	root := archiveRoot(login)
	entries, err := os.ReadDir(root)
	if err != nil {
		return []archiveDay{}
	}
	type archiveRealDay struct {
		date   string
		packed bool
		size   int64
	}
	reals := make([]archiveRealDay, 0, len(entries))
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".tar.gz") {
			if e.IsDir() {
				continue
			}
			date := strings.TrimSuffix(name, ".tar.gz")
			if _, err := time.ParseInLocation(time.DateOnly, date, time.Local); err != nil {
				continue
			}
			var size int64
			if info, err := e.Info(); err == nil {
				size = info.Size()
			}
			reals = append(reals, archiveRealDay{date: date, packed: true, size: size})
			continue
		}
		if !e.IsDir() {
			continue
		}
		if _, err := time.ParseInLocation(time.DateOnly, name, time.Local); err != nil {
			continue
		}
		reals = append(reals, archiveRealDay{
			date:   name,
			packed: false,
			size:   archiveDirSize(filepath.Join(root, name)),
		})
	}

	dbDates, dbSessions := archiveIndexLoad(login)
	dateRows := make(map[int]archiveIndexDate, len(dbDates))
	for _, d := range dbDates {
		dateRows[d.Date] = d
	}

	seen := make(map[int]bool, len(reals))
	days := make([]archiveDay, 0, len(reals))
	for _, rd := range reals {
		dt, err := time.ParseInLocation(time.DateOnly, rd.date, time.Local)
		if err != nil {
			continue
		}
		dateInt := archiveDateInt(dt)
		seen[dateInt] = true
		row, hasRow := dateRows[dateInt]
		var sessions []archiveSession
		if rd.packed {
			// 已打包日内容永不再变：索引行匹配且有会话行时直接取 DB 会话行；
			// 会话行缺失（被清空）时回退现场扫 tar 并回填
			if hasRow && row.Packed && row.Size == rd.size && len(dbSessions[dateInt]) > 0 {
				sessions = dbSessions[dateInt]
				days = append(days, archiveDay{Date: rd.date, Packed: true, Sessions: sessions})
				continue
			}
			sessions = scanArchiveTarGz(filepath.Join(root, rd.date+".tar.gz"))
			archiveIndexPutDay(login, dateInt, rd.size, true)
			archiveIndexPutSessions(login, dateInt, sessions)
		} else if full {
			// 后台对账：全量重扫该日会话并整体替换（不复用 DB 标题）
			sessions = scanArchiveDayDir(filepath.Join(root, rd.date))
			archiveIndexPutSessions(login, dateInt, sessions)
			if !hasRow || row.Packed || row.Size != rd.size {
				archiveIndexPutDay(login, dateInt, rd.size, false)
			}
		} else {
			// 未打包目录：以目录 sid 集合为准，DB 只补标题
			sessions = reconcileArchiveDateDir(login, dateInt, filepath.Join(root, rd.date), dbSessions[dateInt])
			if !hasRow || row.Packed || row.Size != rd.size {
				archiveIndexPutDay(login, dateInt, rd.size, false)
			}
		}
		days = append(days, archiveDay{Date: rd.date, Packed: rd.packed, Sessions: sessions})
	}
	for _, d := range dbDates {
		if !seen[d.Date] {
			archiveIndexDropDay(login, d.Date)
		}
	}
	sort.Slice(days, func(i, j int) bool { return days[i].Date > days[j].Date })
	return days
}

// archiveDirSize 累加目录内所有普通文件的字节数（不计目录本身）。
func archiveDirSize(dir string) int64 {
	var size int64
	filepath.WalkDir(dir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			size += info.Size()
		}
		return nil
	})
	return size
}

// reconcileArchiveDateDir 以目录内 sid 集合为准返回会话列表：
// DB 已有的 sid 复用其标题，缺的读 history.jsonl 解析并补行，DB 多的 sid 删行。
// 索引不可用时等价纯文件扫描（只读文件不写库）。
func reconcileArchiveDateDir(login string, date int, dir string, dbSessions []archiveSession) []archiveSession {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []archiveSession{}
	}
	titles := make(map[string]string, len(dbSessions))
	for _, s := range dbSessions {
		titles[s.ID] = s.Title
	}
	have := make(map[string]bool, len(entries))
	sessions := make([]archiveSession, 0, len(entries))
	var missing []archiveSession
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sid := e.Name()
		if have[sid] {
			continue
		}
		have[sid] = true
		title, ok := titles[sid]
		if !ok {
			if f, err := os.Open(filepath.Join(dir, sid, "history.jsonl")); err == nil {
				title = parseArchiveTitle(f)
				f.Close()
			}
			missing = append(missing, archiveSession{ID: sid, Title: title})
		}
		sessions = append(sessions, archiveSession{ID: sid, Title: title})
	}
	if archiveIndex != nil {
		for _, s := range missing {
			archiveIndexPutSession(login, date, s)
		}
		var stale []string
		for _, s := range dbSessions {
			if !have[s.ID] {
				stale = append(stale, s.ID)
			}
		}
		if len(stale) > 0 {
			archiveIndexDeleteSessions(login, date, stale)
		}
	}
	return sessions
}

// scanArchiveDayDir 全量扫描一个未打包日期目录：为每个会话子目录读 history.jsonl 解析标题。
// 与 reconcileArchiveDateDir 不同，它不复用 DB 已有标题，供后台对账做整体替换。
func scanArchiveDayDir(dir string) []archiveSession {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return []archiveSession{}
	}
	sessions := make([]archiveSession, 0, len(entries))
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		sid := e.Name()
		if seen[sid] {
			continue
		}
		seen[sid] = true
		title := ""
		if f, err := os.Open(filepath.Join(dir, sid, "history.jsonl")); err == nil {
			title = parseArchiveTitle(f)
			f.Close()
		}
		sessions = append(sessions, archiveSession{ID: sid, Title: title})
	}
	return sessions
}

// scanArchiveTarGz 扫描 <date>.tar.gz，成员名形如 <date>/<sid>/...。
// 用 sid 去重，只对 history.jsonl 成员解析标题。
func scanArchiveTarGz(path string) []archiveSession {
	f, err := os.Open(path)
	if err != nil {
		return []archiveSession{}
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		return []archiveSession{}
	}
	defer gr.Close()
	tr := tar.NewReader(gr)

	sessions := []archiveSession{}
	index := map[string]int{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		parts := strings.Split(h.Name, "/")
		if len(parts) < 3 {
			continue
		}
		sid := parts[1]
		if sid == "" {
			continue
		}
		idx, ok := index[sid]
		if !ok {
			idx = len(sessions)
			index[sid] = idx
			sessions = append(sessions, archiveSession{ID: sid})
		}
		if filepath.Base(h.Name) == "history.jsonl" {
			sessions[idx].Title = parseArchiveTitle(tr)
		}
	}
	return sessions
}

// parseArchiveTitle 从 history.jsonl 解析会话标题：
// 优先取最后一条 meta/meta-attrs 的 title 属性；否则回退首条 user 消息文本
// （剥离 system-context、折叠换行/制表为空格、按 rune 截断补 …）。
// 格式错误行跳过。
func parseArchiveTitle(r io.Reader) string {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	var metaTitle, userText string
	gotUser := false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m openai.Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			continue
		}
		if m.Role == "meta" && m.Origin == "meta-attrs" {
			for _, p := range m.Content {
				if p.Type == "title" {
					metaTitle = p.Text
				}
			}
			continue
		}
		if !gotUser && m.Role == "user" {
			gotUser = true
			text := stripSystemContext(messageText(m))
			text = strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ", "\t", " ").Replace(text)
			userText = strings.TrimSpace(text)
		}
	}
	if t := strings.TrimSpace(metaTitle); t != "" {
		return t
	}
	if userText == "" {
		return ""
	}
	if utf8.RuneCountInString(userText) > archiveTitleMaxRunes {
		return string([]rune(userText)[:archiveTitleMaxRunes]) + "…"
	}
	return userText
}

// archiveLoad 读取归档扫描结果（带 5 分钟内存缓存），并返回统计。
func archiveLoad(login string) ([]archiveDay, archiveStat) {
	if v, ok := archiveCache.Load(login); ok {
		if e := v.(*archiveCacheEntry); time.Since(e.builtAt) < archiveCacheTTL {
			return e.days, e.stat
		}
	}
	start := time.Now()
	days := archiveScan(login)
	stat := archiveStats(login, days)
	archiveCache.Store(login, &archiveCacheEntry{
		days:    days,
		stat:    stat,
		builtAt: time.Now(),
	})
	if chatlog != nil {
		chatlog("archive_scan", "login", login,
			"days", stat.Days, "sessions", stat.Sessions,
			"bytes", stat.Bytes, "ms", time.Since(start).Milliseconds())
	}
	return days, stat
}

// invalidateArchiveCache 清除指定用户的归档缓存（测试/后续删除用）。
func invalidateArchiveCache(login string) {
	archiveCache.Delete(login)
}

// archiveStats 计算归档统计：跨度天数（含端点）、归档日数、会话数、总体积。
func archiveStats(login string, days []archiveDay) archiveStat {
	var stat archiveStat
	stat.Days = len(days)
	for _, d := range days {
		stat.Sessions += len(d.Sessions)
	}
	if len(days) > 0 {
		stat.SpanDays = 1
		if len(days) > 1 {
			earliest, err1 := time.Parse(time.DateOnly, days[len(days)-1].Date)
			latest, err2 := time.Parse(time.DateOnly, days[0].Date)
			if err1 == nil && err2 == nil {
				if n := int(latest.Sub(earliest).Hours()/24) + 1; n > 0 {
					stat.SpanDays = n
				}
			}
		}
	}
	if n, ok := archiveIndexSumBytes(login); ok {
		stat.Bytes = n
		return stat
	}
	// 索引不可用时退化为文件系统清点
	stat.Bytes = archiveDiskBytes(login)
	return stat
}

// archiveDiskBytes 直接清点归档目录的文件字节数（仅在索引不可用时使用）。
func archiveDiskBytes(login string) int64 {
	var total int64
	root := archiveRoot(login)
	entries, err := os.ReadDir(root)
	if err != nil {
		return 0
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasSuffix(name, ".tar.gz") && !e.IsDir() {
			date := strings.TrimSuffix(name, ".tar.gz")
			if _, err := time.ParseInLocation(time.DateOnly, date, time.Local); err != nil {
				continue
			}
			if info, err := e.Info(); err == nil {
				total += info.Size()
			}
			continue
		}
		if !e.IsDir() {
			continue
		}
		if _, err := time.ParseInLocation(time.DateOnly, name, time.Local); err != nil {
			continue
		}
		total += archiveDirSize(filepath.Join(root, name))
	}
	return total
}
