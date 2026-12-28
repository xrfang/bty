package serve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// 本文件覆盖 GET /api/sessions/search 的行为：
// 过滤口径（标题 + user/assistant 正文、剥离 system-context、跳过 tool/meta/reasoning）、
// 大小写不敏感、多词 AND、聚合排序（标题优先 + updated 倒序）、per-user 隔离、q 下限、
// 片段截断、路由不被 /api/sessions/{id} 吞掉，以及 search.txt 缓存刷新/巡检机制。

// searchEnv 搜索测试的最小环境（独立临时 workdir + 一个用户 + 设备 cookie）。
type searchEnv struct {
	t     *testing.T
	tmp   string
	uid   uint64
	login string
	dev   string
}

// setupSearchEnv 建环境：临时目录 + 隔离 DB + 注册路由 + 一个用户。
func setupSearchEnv(t *testing.T, port int) *searchEnv {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(port, tmp)
	register()
	loginCache = sync.Map{}
	const login = "search-tester"
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, "SearchTester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login)
	if row == nil {
		t.Fatal("failed to create test user")
	}
	uid := row.Uint("id")
	loginCache.Store(uid, login)
	return &searchEnv{t: t, tmp: tmp, uid: uid, login: login, dev: bindTestDevice(t, uid)}
}

// addUser 再建一个用户（per-user 隔离用），返回其 uid / login / dev。
func (e *searchEnv) addUser(login string) (uint64, string) {
	e.t.Helper()
	dbop.Exec(cf.DB(),
		`INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		login, "x", 0, login)
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)
	return uid, bindTestDevice(e.t, uid)
}

// refreshSession 调用被测的 refreshSearchCache 生成/更新该会话的 search.txt。
func (e *searchEnv) refreshSession(sid string) {
	e.t.Helper()
	row := dbop.QueryRow(cf.DB(), "SELECT user_id FROM sessions WHERE id=?", sid)
	if row == nil {
		e.t.Fatalf("session %s not found", sid)
	}
	if err := refreshSearchCache(row.Uint("user_id"), sid); err != nil {
		e.t.Fatalf("refreshSearchCache(%s): %v", sid, err)
	}
}

// addSession 插入一个会话并生成 search.txt（纯标题即可搜）；ago 为相对现在的时间偏移。
func (e *searchEnv) addSession(uid uint64, sid, title string, ago time.Duration) {
	e.t.Helper()
	dbop.Exec(cf.DB(),
		`INSERT INTO sessions (id, user_id, title, updated) VALUES (?, ?, ?, ?)`,
		sid, uid, title, time.Now().Add(ago).Unix())
	if err := os.MkdirAll(SessionDir(LoginOf(uid), sid), 0o755); err != nil {
		e.t.Fatalf("mkdir session dir: %v", err)
	}
	e.refreshSession(sid)
}

// appendMsgs 用 SDK 真实写入消息（生成一致的 jsonl + idx），随后刷新 search.txt。
func (e *searchEnv) appendMsgs(login, sid string, msgs ...openai.Message) {
	e.t.Helper()
	e.appendRaw(login, sid, msgs...)
	e.refreshSession(sid)
}

// appendRaw 只写历史、不刷新缓存（用于验证 reconcile 补漏）。
func (e *searchEnv) appendRaw(login, sid string, msgs ...openai.Message) {
	e.t.Helper()
	f, err := history.Folder(workDir)
	if err != nil {
		e.t.Fatalf("history.Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		e.t.Fatalf("bind: %v", err)
	}
	for i, m := range msgs {
		if m.ID == "" {
			m.ID = fmt.Sprintf("m%d", i)
		}
		m.UnixSecs = int64(1700000000 + i)
		if err := f.Append(m); err != nil {
			e.t.Fatalf("append #%d: %v", i, err)
		}
	}
}

// say 构造指定 role 的纯文本消息（role 可为 user/assistant/tool/meta/system）。
func say(role, text string) openai.Message {
	m := openai.UserText(text)
	m.Role = role
	return m
}

// doSearch 调 GET /api/sessions/search?q=，返回业务码与结果列表。
func doSearch(t *testing.T, dev, q string) (int, []searchHit) {
	t.Helper()
	u := "/api/sessions/search?" + url.Values{"q": {q}}.Encode()
	req := httptest.NewRequest("GET", u, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var env struct {
		Code int         `json:"code"`
		Data []searchHit `json:"data"`
		Mesg string      `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if env.Code != http.StatusOK {
		t.Fatalf("code=%d mesg=%s body=%s", env.Code, env.Mesg, rr.Body.String())
	}
	return env.Code, env.Data
}

// searchOne 断言恰好命中一条并返回它。
func searchOne(t *testing.T, e *searchEnv, q, wantSID string) searchHit {
	t.Helper()
	_, hits := doSearch(t, e.dev, q)
	if len(hits) != 1 {
		t.Fatalf("q=%q 命中数=%d, want 1 (hits=%+v)", q, len(hits), hits)
	}
	if hits[0].SID != wantSID {
		t.Fatalf("q=%q 命中会话=%s, want %s", q, hits[0].SID, wantSID)
	}
	return hits[0]
}

// TestSearchTitleHit：标题命中 → hit_role=title，片段带「标题：」前缀；
// 标题与正文同时命中时只出一条（标题优先，不重复占位）。
func TestSearchTitleHit(t *testing.T) {
	e := setupSearchEnv(t, 18931)
	const sid = "0190d5d0-1234-7000-8000-srch0title01"
	e.addSession(e.uid, sid, "关于 Zebra 的讨论", -time.Hour)
	e.appendMsgs(e.login, sid, openai.UserText("正文里也提到 zebra 一次"))

	hit := searchOne(t, e, "zebra", sid)
	if hit.HitRole != "title" {
		t.Errorf("hit_role=%q, want title", hit.HitRole)
	}
	if !strings.HasPrefix(hit.HitSnippet, "标题：") {
		t.Errorf("标题命中片段=%q, 期望以 标题： 开头", hit.HitSnippet)
	}
	if hit.Title != "关于 Zebra 的讨论" || hit.Updated == 0 {
		t.Errorf("标题/时间字段异常: %+v", hit)
	}
}

// TestSearchBodyHitRole：正文命中区分 user / assistant 两类 role。
func TestSearchBodyHitRole(t *testing.T) {
	e := setupSearchEnv(t, 18932)
	const sidU = "0190d5d0-1234-7000-8000-srch0bodyu01"
	const sidA = "0190d5d0-1234-7000-8000-srch0bodya01"
	e.addSession(e.uid, sidU, "会话U", -2*time.Hour)
	e.addSession(e.uid, sidA, "会话A", -time.Hour)
	e.appendMsgs(e.login, sidU, openai.UserText("请帮我找 zebrafish 的资料"))
	e.appendMsgs(e.login, sidA, say("assistant", "quokka 是一种小动物"))

	if h := searchOne(t, e, "zebrafish", sidU); h.HitRole != "user" {
		t.Errorf("user 正文命中 hit_role=%q, want user", h.HitRole)
	}
	if h := searchOne(t, e, "quokka", sidA); h.HitRole != "assistant" {
		t.Errorf("assistant 正文命中 hit_role=%q, want assistant", h.HitRole)
	}
}

// TestSearchSkipsSystemContext：<system-context> 里的关键字不算命中；
// 同一会话里 visible 部分命中时仍能命。
func TestSearchSkipsSystemContext(t *testing.T) {
	e := setupSearchEnv(t, 18933)
	const sid = "0190d5d0-1234-7000-8000-srch0sysc001"
	e.addSession(e.uid, sid, "会话", -time.Hour)
	e.appendMsgs(e.login, sid, openai.UserText(
		"<system-context># 当前目录\nhiddenctxword 出现在上下文里\n</system-context>请问 visibleword 怎么用"))

	if _, hits := doSearch(t, e.dev, "hiddenctxword"); len(hits) != 0 {
		t.Errorf("system-context 内关键字不应命中，got %+v", hits)
	}
	if h := searchOne(t, e, "visibleword", sid); h.HitRole != "user" {
		t.Errorf("visible 部分应命中，got %+v", h)
	}
}

// TestSearchSkipsNonChatRoles：tool / meta / system 消息与 SDK 合成消息（origin 非空）都不入索引。
func TestSearchSkipsNonChatRoles(t *testing.T) {
	e := setupSearchEnv(t, 18934)
	const sid = "0190d5d0-1234-7000-8000-srch0role001"
	e.addSession(e.uid, sid, "会话", -time.Hour)
	synth := openai.UserText("originword 出现在合成消息里")
	synth.Origin = "length-feedback"
	e.appendMsgs(e.login, sid,
		say("tool", "toolword 工具输出"),
		say("meta", "metaword 元信息"),
		say("system", "systemword 系统指令"),
		synth,
		openai.UserText("正常消息 normalword"),
	)
	for _, q := range []string{"toolword", "metaword", "systemword", "originword"} {
		if _, hits := doSearch(t, e.dev, q); len(hits) != 0 {
			t.Errorf("q=%q 不应命中（非 user/assistant 或合成消息），got %+v", q, hits)
		}
	}
	if h := searchOne(t, e, "normalword", sid); h.HitRole != "user" {
		t.Errorf("正常 user 消息应命中，got %+v", h)
	}
}

// TestSearchSkipsReasoningAndToolCalls：reasoning_content 与 tool_calls 不入索引，可见正文仍可搜。
func TestSearchSkipsReasoningAndToolCalls(t *testing.T) {
	e := setupSearchEnv(t, 18935)
	const sid = "0190d5d0-1234-7000-8000-srch0reas001"
	e.addSession(e.uid, sid, "会话", -time.Hour)
	// 用 json.Unmarshal 走落盘同一路径（reasoning_content / tool_calls 字段）。
	raw := `{"role":"assistant","content":"visibleanswer",` +
		`"reasoning_content":"thoughtword 思考过程",` +
		`"tool_calls":[{"id":"t1","type":"function",` +
		`"function":{"name":"grep","arguments":"{\"pattern\":\"callword\"}"}}]}`
	var m openai.Message
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	e.appendMsgs(e.login, sid, m)

	for _, q := range []string{"thoughtword", "callword", "grep"} {
		if _, hits := doSearch(t, e.dev, q); len(hits) != 0 {
			t.Errorf("q=%q 不应命中（reasoning/tool_calls），got %+v", q, hits)
		}
	}
	if h := searchOne(t, e, "visibleanswer", sid); h.HitRole != "assistant" {
		t.Errorf("可见正文应命中 assistant，got %+v", h)
	}
}

// TestSearchCaseInsensitive：标题与正文都大小写不敏感。
func TestSearchCaseInsensitive(t *testing.T) {
	e := setupSearchEnv(t, 18936)
	const sidT = "0190d5d0-1234-7000-8000-srch0caseT01"
	const sidB = "0190d5d0-1234-7000-8000-srch0caseB01"
	e.addSession(e.uid, sidT, "MiXeD-CaSe-Title", -2*time.Hour)
	e.addSession(e.uid, sidB, "另一个会话", -time.Hour)
	e.appendMsgs(e.login, sidB, openai.UserText("Hello WORLD 正文"))

	if h := searchOne(t, e, "mixed-case-title", sidT); h.HitRole != "title" {
		t.Errorf("标题大小写不敏感失败: %+v", h)
	}
	if h := searchOne(t, e, "world", sidB); h.HitRole != "user" {
		t.Errorf("正文大小写不敏感失败: %+v", h)
	}
}

// TestSearchQueryTooShort：q 长度 < 2（含空串、纯空白、单字符）直接返回空列表。
func TestSearchQueryTooShort(t *testing.T) {
	e := setupSearchEnv(t, 18937)
	const sid = "0190d5d0-1234-7000-8000-srch0short01"
	e.addSession(e.uid, sid, "a b", -time.Hour)
	e.appendMsgs(e.login, sid, openai.UserText("a"))

	for _, q := range []string{"", "a", "   ", " a "} {
		if _, hits := doSearch(t, e.dev, q); len(hits) != 0 {
			t.Errorf("q=%q 应返回空列表，got %+v", q, hits)
		}
	}
}

// TestSearchOrderingTitleFirstThenUpdatedDesc：标题命中整体排在正文命中之前，
// 同级内按 updated 倒序。
func TestSearchOrderingTitleFirstThenUpdatedDesc(t *testing.T) {
	e := setupSearchEnv(t, 18938)
	// 标题命中：t1 较旧、t2 最新；正文命中：b1 较新、b2 最旧。
	const tOld = "0190d5d0-1234-7000-8000-srch0ord00t1"
	const tNew = "0190d5d0-1234-7000-8000-srch0ord00t2"
	const bNew = "0190d5d0-1234-7000-8000-srch0ord00b1"
	const bOld = "0190d5d0-1234-7000-8000-srch0ord00b2"
	e.addSession(e.uid, tOld, "旧标题 sortword", -5*time.Hour)
	e.addSession(e.uid, tNew, "新标题 sortword", -time.Hour)
	e.addSession(e.uid, bNew, "正文会话1", -2*time.Hour)
	e.addSession(e.uid, bOld, "正文会话2", -30*time.Hour)
	for _, sid := range []string{tOld, tNew, bNew, bOld} {
		e.appendMsgs(e.login, sid, openai.UserText("正文含 sortword"))
	}

	_, hits := doSearch(t, e.dev, "sortword")
	want := []string{tNew, tOld, bNew, bOld}
	if len(hits) != len(want) {
		t.Fatalf("命中数=%d, want %d (hits=%+v)", len(hits), len(want), hits)
	}
	for i, w := range want {
		if hits[i].SID != w {
			t.Errorf("第 %d 条 sid=%s, want %s（全序=%v）", i, hits[i].SID, w, hitSIDs(hits))
		}
	}
	// 标题命中两条 role=title，正文命中两条 role=user。
	for i, w := range []string{"title", "title", "user", "user"} {
		if hits[i].HitRole != w {
			t.Errorf("第 %d 条 hit_role=%q, want %q", i, hits[i].HitRole, w)
		}
	}
}

// hitSIDs 提取结果列表的 sid（断言失败时便于阅读）。
func hitSIDs(hits []searchHit) []string {
	out := make([]string, 0, len(hits))
	for _, h := range hits {
		out = append(out, h.SID)
	}
	return out
}

// TestSearchPerUserIsolation：A 用户搜不到 B 用户会话（标题与正文都不越界）。
func TestSearchPerUserIsolation(t *testing.T) {
	e := setupSearchEnv(t, 18939)
	uidB, devB := e.addUser("search-other")
	const sidB = "0190d5d0-1234-7000-8000-srch0iso00001"
	e.addSession(uidB, sidB, "别人的 secretword 标题", -time.Hour)
	e.appendMsgs("search-other", sidB, openai.UserText("别人的 secretword 正文"))
	e.addSession(e.uid, "0190d5d0-1234-7000-8000-srch0iso0000a", "我的会话", -time.Hour)

	if _, hits := doSearch(t, e.dev, "secretword"); len(hits) != 0 {
		t.Errorf("A 用户不应搜到 B 用户会话，got %+v", hits)
	}
	if h := searchOne2(t, devB, "secretword", sidB); h.HitRole != "title" {
		t.Errorf("B 用户应搜到自己的会话，got %+v", h)
	}
}

// searchOne2 同 searchOne，但显式指定设备 cookie（跨用户场景用）。
func searchOne2(t *testing.T, dev, q, wantSID string) searchHit {
	t.Helper()
	_, hits := doSearch(t, dev, q)
	if len(hits) != 1 || hits[0].SID != wantSID {
		t.Fatalf("q=%q 命中=%+v, want 单条 %s", q, hits, wantSID)
	}
	return hits[0]
}

// TestSearchSnippetTruncation：长正文只截命中点前后各 60 rune，两侧加省略号；
// 短正文不加省略号。
func TestSearchSnippetTruncation(t *testing.T) {
	e := setupSearchEnv(t, 18940)
	const sidLong = "0190d5d0-1234-7000-8000-srch0snipL01"
	const sidShort = "0190d5d0-1234-7000-8000-srch0snipS01"
	e.addSession(e.uid, sidLong, "长消息", -2*time.Hour)
	e.addSession(e.uid, sidShort, "短消息", -time.Hour)
	long := strings.Repeat("前", 200) + "longneedle" + strings.Repeat("后", 200)
	e.appendMsgs(e.login, sidLong, openai.UserText(long))
	e.appendMsgs(e.login, sidShort, openai.UserText("很短 shortneedle 的一句"))

	h := searchOne(t, e, "longneedle", sidLong)
	if !strings.HasPrefix(h.HitSnippet, "…") || !strings.HasSuffix(h.HitSnippet, "…") {
		t.Errorf("长正文片段应两侧带省略号: %q", h.HitSnippet)
	}
	if got, want := len([]rune(h.HitSnippet)), 60+len("longneedle")+60+2; got != want {
		t.Errorf("片段 rune 数=%d, want %d", got, want)
	}
	if !strings.Contains(h.HitSnippet, "longneedle") {
		t.Errorf("片段应含关键字: %q", h.HitSnippet)
	}

	short := searchOne(t, e, "shortneedle", sidShort)
	if strings.Contains(short.HitSnippet, "…") {
		t.Errorf("短正文片段不应带省略号: %q", short.HitSnippet)
	}
}

// TestSearchRouteNotSwallowedBySessionID：/api/sessions/search 必须走搜索 handler，
// 不能被 /api/sessions/{id} 当成 id="search" 处理。
func TestSearchRouteNotSwallowedBySessionID(t *testing.T) {
	e := setupSearchEnv(t, 18941)
	const sid = "0190d5d0-1234-7000-8000-srch0rout001"
	e.addSession(e.uid, sid, "路由测试 routeword", -time.Hour)

	req := httptest.NewRequest("GET", "/api/sessions/search?q=routeword", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, e.dev)
	if rr.Code != http.StatusOK {
		t.Fatalf("HTTP 状态码=%d, body=%s", rr.Code, rr.Body.String())
	}
	var env struct {
		Code int             `json:"code"`
		Data json.RawMessage `json:"data"`
		Mesg string          `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	if env.Code != http.StatusOK {
		t.Fatalf("业务码=%d mesg=%s（疑似被 /api/sessions/{id} 吞掉）", env.Code, env.Mesg)
	}
	var hits []searchHit
	if err := json.Unmarshal(env.Data, &hits); err != nil {
		t.Fatalf("data 不是搜索结果数组: %v (data=%s)", err, env.Data)
	}
	if len(hits) != 1 || hits[0].SID != sid {
		t.Fatalf("搜索结果异常: %+v", hits)
	}
}

// TestSearchCacheRefresh：refreshSearchCache 幂等；history 增长（size 变化）后再次刷新可见新正文。
func TestSearchCacheRefresh(t *testing.T) {
	e := setupSearchEnv(t, 18942)
	const sid = "0190d5d0-1234-7000-8000-srch0cach001"
	if _, hits := doSearch(t, e.dev, "cacheword"); len(hits) != 0 {
		t.Fatalf("初始应无命中，got %+v", hits)
	}
	e.addSession(e.uid, sid, "缓存 cacheword", -time.Hour)
	if h := searchOne(t, e, "cacheword", sid); h.HitRole != "title" {
		t.Errorf("纯标题命中 hit_role=%q, want title", h.HitRole)
	}

	path := searchCachePath(e.login, sid)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读缓存失败: %v", err)
	}
	e.refreshSession(sid)
	after, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("读缓存失败: %v", err)
	}
	if !bytes.Equal(before, after) {
		t.Errorf("refreshSearchCache 应幂等，缓存内容发生变化")
	}

	e.appendMsgs(e.login, sid, openai.UserText("bodycache 正文"))
	if _, hits := doSearch(t, e.dev, "bodycache"); len(hits) != 1 {
		t.Errorf("size 变化后刷新应命中新正文，got %+v", hits)
	}
}

// TestSearchWindowAndOriginFilter：30 天外的会话、origin 非空（定时任务）的会话不参与搜索。
func TestSearchWindowAndOriginFilter(t *testing.T) {
	e := setupSearchEnv(t, 18943)
	const sidOld = "0190d5d0-1234-7000-8000-srch0win0001"
	e.addSession(e.uid, sidOld, "很久以前 windowword 标题", -40*24*time.Hour)
	e.appendMsgs(e.login, sidOld, openai.UserText("windowword 正文"))
	const sidSched = "0190d5d0-1234-7000-8000-srch0win0003"
	dbop.Exec(cf.DB(),
		`INSERT INTO sessions (id, user_id, title, origin, updated) VALUES (?, ?, ?, ?, ?)`,
		sidSched, e.uid, "定时 windowword", "scheduled", time.Now().Add(-time.Hour).Unix())
	e.appendMsgs(e.login, sidSched, openai.UserText("windowword 正文"))

	if _, hits := doSearch(t, e.dev, "windowword"); len(hits) != 0 {
		t.Errorf("30 天外与 origin 非空会话不应命中，got %+v", hits)
	}
}

// TestSearchMultiWordAND：多词空格分词后全部命中才算命中（可跨消息、跨标题+正文分布）。
func TestSearchMultiWordAND(t *testing.T) {
	e := setupSearchEnv(t, 18944)
	const sidMix = "0190d5d0-1234-7000-8000-srch0and0001"
	const sidSpan = "0190d5d0-1234-7000-8000-srch0and0002"
	const sidMiss = "0190d5d0-1234-7000-8000-srch0and0003"
	const sidTitle = "0190d5d0-1234-7000-8000-srch0and0004"
	e.addSession(e.uid, sidMix, "多词 alpha 标题", -4*time.Hour)
	e.addSession(e.uid, sidSpan, "跨消息会话", -3*time.Hour)
	e.addSession(e.uid, sidMiss, "只有 alpha 标题", -2*time.Hour)
	e.addSession(e.uid, sidTitle, "alpha beta 都在标题", -time.Hour)
	e.appendMsgs(e.login, sidMix, openai.UserText("beta 出现在正文"))
	e.appendMsgs(e.login, sidSpan,
		openai.UserText("gamma 第一条"),
		say("assistant", "delta 第二条"))
	e.appendMsgs(e.login, sidMiss, openai.UserText("无关内容"))
	e.appendMsgs(e.login, sidTitle, openai.UserText("无关内容"))

	// alpha beta：sidMix（标题+正文混合）、sidTitle（都在标题）命中，sidMiss 缺 beta 不命中。
	_, hits := doSearch(t, e.dev, "alpha beta")
	got := map[string]string{}
	for _, h := range hits {
		got[h.SID] = h.HitRole
	}
	if len(got) != 2 || got[sidMix] != "user" || got[sidTitle] != "title" {
		t.Fatalf("alpha beta 命中异常: %+v", hits)
	}
	// gamma delta：跨消息分布，全部 token 命中才命中。
	if h := searchOne(t, e, "gamma delta", sidSpan); h.HitRole != "user" {
		t.Errorf("跨消息命中 hit_role=%q, want user", h.HitRole)
	}
	// 缺一个 token 不命中。
	if _, hits := doSearch(t, e.dev, "alpha gamma"); len(hits) != 0 {
		t.Errorf("缺 token 不应命中，got %+v", hits)
	}
}

// TestSearchScheduledSessionNoCache：origin 非空的会话不生成 search.txt，reconcile 后仍无缓存。
func TestSearchScheduledSessionNoCache(t *testing.T) {
	e := setupSearchEnv(t, 18945)
	const sid = "0190d5d0-1234-7000-8000-srch0noc0001"
	dbop.Exec(cf.DB(),
		`INSERT INTO sessions (id, user_id, title, origin, updated) VALUES (?, ?, ?, ?, ?)`,
		sid, e.uid, "定时 schedword", "scheduled", time.Now().Add(-time.Hour).Unix())
	e.appendMsgs(e.login, sid, openai.UserText("schedword 正文"))

	path := searchCachePath(e.login, sid)
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("origin 非空会话不应生成 search.txt, stat err=%v", err)
	}
	reconcileSearchCache()
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reconcile 后 origin 非空会话仍不应有 search.txt, stat err=%v", err)
	}
	if _, hits := doSearch(t, e.dev, "schedword"); len(hits) != 0 {
		t.Errorf("origin 非空会话不应参与搜索，got %+v", hits)
	}
}

// TestSearchReconcileVersionMismatch：缓存 header.version 与 history.jsonl 字节数不等时，reconcile 重新生成。
func TestSearchReconcileVersionMismatch(t *testing.T) {
	e := setupSearchEnv(t, 18946)
	const sid = "0190d5d0-1234-7000-8000-srch0ver0001"
	e.addSession(e.uid, sid, "版本校验会话", -time.Hour)
	e.appendMsgs(e.login, sid, openai.UserText("firstword 第一条"))

	path := searchCachePath(e.login, sid)
	v1, _, _, ok := readSearchCacheHeader(path)
	if !ok {
		t.Fatalf("读缓存头失败: %s", path)
	}
	// 绕过刷新直接追加，缓存 version 落后于 history.jsonl 字节数。
	e.appendRaw(e.login, sid, openai.UserText("lastword 第二条"))
	if v2, _, _, ok := readSearchCacheHeader(path); !ok || v2 != v1 {
		t.Fatalf("绕过刷新后缓存头应不变: v1=%d v2=%d ok=%v", v1, v2, ok)
	}
	if _, hits := doSearch(t, e.dev, "lastword"); len(hits) != 0 {
		t.Errorf("缓存未刷新前不应搜到新正文，got %+v", hits)
	}

	reconcileSearchCache()
	v3, _, _, ok := readSearchCacheHeader(path)
	if !ok || v3 <= v1 {
		t.Errorf("reconcile 后 version 应更新: v1=%d v3=%d ok=%v", v1, v3, ok)
	}
	if h := searchOne(t, e, "lastword", sid); h.HitRole != "user" {
		t.Errorf("reconcile 后应命中新正文，got %+v", h)
	}
}

// TestSearchCacheLegacyTextTimeHeader：旧格式（缓存头 updated 为文本时间、非 unix 秒）
// 的缓存视为损坏：parseSearchCacheHeader ok=false、scanSearchCacheFile 返回 nil；
// refreshSearchCache 会将其重写为新格式（数字 unix 秒）缓存头。
func TestSearchCacheLegacyTextTimeHeader(t *testing.T) {
	e := setupSearchEnv(t, 18947)
	const sid = "0190d5d0-1234-7000-8000-srch0leg0001"
	e.addSession(e.uid, sid, "旧头 legacyword 标题", -time.Hour)
	e.appendMsgs(e.login, sid, openai.UserText("legacyword 正文"))

	path := searchCachePath(e.login, sid)
	// 用旧格式头覆盖：updated 字段为文本时间（非整数），模拟改造前的缓存文件。
	legacy := "#\t0\t2025-01-01 00:00:00\t旧头 legacyword 标题\nuser\tlegacyword 正文\n"
	if err := os.WriteFile(path, []byte(legacy), 0o644); err != nil {
		t.Fatalf("写旧格式缓存失败: %v", err)
	}
	headLine, _, _ := strings.Cut(legacy, "\n")
	if _, _, _, ok := parseSearchCacheHeader(headLine); ok {
		t.Fatal("旧格式（文本时间）缓存头应判为非法: ok=true")
	}
	if h := scanSearchCacheFile(path, sid, []string{"legacyword"}); h != nil {
		t.Fatalf("旧格式缓存不应被扫描命中，got %+v", h)
	}
	e.refreshSession(sid)
	if _, _, _, ok := readSearchCacheHeader(path); !ok {
		t.Fatal("refreshSearchCache 后应重写为合法新格式头")
	}
	if h := searchOne(t, e, "legacyword", sid); h.HitRole != "title" {
		t.Errorf("刷新后应命中，hit_role=%q", h.HitRole)
	}
}
