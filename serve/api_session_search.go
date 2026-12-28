package serve

import (
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/openai"
)

// searchHit 是会话搜索的单条结果（与前端 lib/api 的 SearchHit 一一对应）。
// hit_role 取值：title=标题命中 / user=用户消息命中 / assistant=助手回复命中。
type searchHit struct {
	SID        string `json:"sid"`
	Title      string `json:"title"`
	Updated    int64  `json:"updated"`
	HitRole    string `json:"hit_role"`
	HitSnippet string `json:"hit_snippet"`
}

// searchHitLimit 单次搜索返回的结果上限（标题命中与正文命中合并后截断）。
const searchHitLimit = 50

// searchSnippetRadius 命中片段在命中点前后各保留的 rune 数。
const searchSnippetRadius = 60

// searchMinQueryRunes 查询下限：不足 2 个字符直接返回空（避免全量扫出半壁江山）。
const searchMinQueryRunes = 2

// searchWindow 只搜最近 30 天内更新的会话（unix 秒）。
const searchWindow = 30 * 24 * 3600

// handleSearchSessions GET /api/sessions/search?q=
//
// 当前用户在 30 天窗口内的会话搜索：标题 + 正文（user/assistant 的 text part）。
// 纯读每会话的 search.txt 缓存文件，不查 sqlite、无内存缓存、无 TTL；
// 多词按空白分词后 AND 匹配，结果「标题命中优先 + updated 倒序」，截 50。
// 路由 /api/sessions/search 是字面量路径，Go 1.22 ServeMux 下优先于 /api/sessions/{id}。
func handleSearchSessions(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	q := strings.TrimSpace(arg.Get[string](a, "q"))
	if utf8.RuneCountInString(q) < searchMinQueryRunes {
		return hap.Reply(http.StatusOK).WithData([]searchHit{})
	}
	tokens := strings.Fields(strings.ToLower(q))
	if len(tokens) == 0 {
		return hap.Reply(http.StatusOK).WithData([]searchHit{})
	}
	root := userDataDir(LoginOf(uid))
	entries, err := os.ReadDir(root)
	if err != nil {
		return hap.Reply(http.StatusOK).WithData([]searchHit{})
	}
	// 每个会话目录并发扫一份缓存；结果按下标写回以保持与目录顺序无关的可复现性。
	slots := make([]*searchHit, len(entries))
	var wg sync.WaitGroup
	sem := make(chan struct{}, searchWorkers())
	for i, de := range entries {
		if !de.IsDir() {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(i int, sid string) {
			defer wg.Done()
			defer func() { <-sem }()
			slots[i] = scanSearchCacheFile(filepath.Join(root, sid, searchCacheFileName), sid, tokens)
		}(i, de.Name())
	}
	wg.Wait()
	var titleHits, bodyHits []searchHit
	for _, h := range slots {
		if h == nil {
			continue
		}
		if h.HitRole == "title" {
			titleHits = append(titleHits, *h)
		} else {
			bodyHits = append(bodyHits, *h)
		}
	}
	// updated 是 unix 秒，按数值倒序。
	byUpdatedDesc := func(s []searchHit) {
		sort.SliceStable(s, func(i, j int) bool { return s[i].Updated > s[j].Updated })
	}
	byUpdatedDesc(titleHits)
	byUpdatedDesc(bodyHits)
	hits := append(titleHits, bodyHits...)
	if len(hits) > searchHitLimit {
		hits = hits[:searchHitLimit]
	}
	if hits == nil {
		hits = []searchHit{}
	}
	return hap.Reply(http.StatusOK).WithData(hits)
}

// searchSnippet 在 text（lower 为其小写投影）中查找 needle（小写）并返回命中点
// 前后各 searchSnippetRadius rune 的片段，被截断的一侧加省略号。未命中返回 false。
func searchSnippet(text, lower, needle string) (string, bool) {
	before, _, ok := strings.Cut(lower, needle)
	if !ok {
		return "", false
	}
	// 小写化在个别字符上会改变字节长度，故按 rune 计数换算回原文位置。
	start := utf8.RuneCountInString(before)
	end := start + utf8.RuneCountInString(needle)
	runes := []rune(text)
	if start > len(runes) {
		return "", false
	}
	end = min(end, len(runes))
	lo := max(start-searchSnippetRadius, 0)
	hi := min(end+searchSnippetRadius, len(runes))
	var sb strings.Builder
	if lo > 0 {
		sb.WriteString("…")
	}
	sb.WriteString(string(runes[lo:hi]))
	if hi < len(runes) {
		sb.WriteString("…")
	}
	return sb.String(), true
}

// searchWorkers 并发扫描 search.txt 的并发度：按 CPU 数封顶 8。
func searchWorkers() int {
	n := min(max(runtime.NumCPU(), 1), 8)
	return n
}

// scanSearchCacheFile 读取单个会话的 search.txt 并做多词 AND 匹配。
// 返回 nil 表示：文件缺失/损坏、会话不在 30 天窗口内、或未全部命中 tokens。
// 全部 token 都在标题里算标题命中；否则取正文行作锚点（优先 tokens[0] 所在行）。
func scanSearchCacheFile(path string, sid string, tokens []string) *searchHit {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	lines := strings.Split(string(data), "\n")
	_, updated, title, ok := parseSearchCacheHeader(lines[0])
	if !ok || updated < time.Now().Unix()-searchWindow {
		return nil
	}
	type cacheRow struct{ role, content, lower string }
	var rows []cacheRow
	for _, ln := range lines[1:] {
		if ln == "" {
			continue
		}
		role, content, found := strings.Cut(ln, "\t")
		if !found {
			continue
		}
		rows = append(rows, cacheRow{role: role, content: content, lower: strings.ToLower(content)})
	}
	titleLower := strings.ToLower(title)
	// 标题 + 全部正文行的小写拼接做 AND 判定（token 可跨标题/消息分布）。
	var blob strings.Builder
	blob.WriteString(titleLower)
	for _, r := range rows {
		blob.WriteString("\n")
		blob.WriteString(r.lower)
	}
	all := blob.String()
	for _, tok := range tokens {
		if !strings.Contains(all, tok) {
			return nil
		}
	}
	titleHit := true
	for _, tok := range tokens {
		if !strings.Contains(titleLower, tok) {
			titleHit = false
			break
		}
	}
	if titleHit {
		return &searchHit{
			SID:        sid,
			Title:      title,
			Updated:    updated,
			HitRole:    "title",
			HitSnippet: "标题：" + title,
		}
	}
	anchorIdx := -1
	for i := range rows {
		if strings.Contains(rows[i].lower, tokens[0]) {
			anchorIdx = i
			break
		}
	}
	if anchorIdx < 0 {
		for i := range rows {
			for _, tok := range tokens {
				if strings.Contains(rows[i].lower, tok) {
					anchorIdx = i
					break
				}
			}
			if anchorIdx >= 0 {
				break
			}
		}
	}
	if anchorIdx < 0 {
		return nil
	}
	anchor := rows[anchorIdx]
	hitTok := tokens[0]
	for _, tok := range tokens {
		if strings.Contains(anchor.lower, tok) {
			hitTok = tok
			break
		}
	}
	snippet, ok := searchSnippet(anchor.content, anchor.lower, hitTok)
	if !ok {
		snippet = anchor.content
	}
	return &searchHit{
		SID:        sid,
		Title:      title,
		Updated:    updated,
		HitRole:    anchor.role,
		HitSnippet: snippet,
	}
}

// messageText 拼接消息中所有 type=text 的 content part（忽略图片等其它 part）。
func messageText(m openai.Message) string {
	var parts []string
	for _, cp := range m.Content {
		if cp.Type != "text" || cp.Text == "" {
			continue
		}
		parts = append(parts, cp.Text)
	}
	return strings.Join(parts, "\n")
}
