package serve

import (
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"go.xrfang.cn/dbop/v2"
)

// TestSessionMetaTitle 验证 title 随 meta 写入 history.jsonl：非空时写入，空时不写（保持现状，不污染旧 meta）。
func TestSessionMetaTitle(t *testing.T) {
	uid, login := setupHistoryTest(t, 18950)

	// title 非空：写入 meta
	const sid = "0190d5d0-1234-7000-8000-000titlemeta1"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "测试标题")
	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta: %v", err)
	}
	attrs := readMetaAttrs(t, login, sid)
	if got := attrs["title"]; got != "测试标题" {
		t.Errorf("title=%q, want %q", got, "测试标题")
	}
	t.Logf("✓ title 非空写入 meta: %q", attrs["title"])

	// title 为空：不写入 meta（空值按「保持现状」跳过）
	const sidEmpty = "0190d5d0-1234-7000-8000-000titlemeta2"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sidEmpty, uid, "")
	if err := setSessionMeta(uid, sidEmpty); err != nil {
		t.Fatalf("setSessionMeta(空 title): %v", err)
	}
	attrsEmpty := readMetaAttrs(t, login, sidEmpty)
	if got, ok := attrsEmpty["title"]; ok {
		t.Errorf("空 title 不应写入 meta, got %q", got)
	}
	t.Logf("✓ title 为空不写 meta")
}

// TestGenerateSessionTitleSkipsWhenTitleSet 验证 title 非空时 generateSessionTitle 直接退出：
// 不创建 LLM 客户端、不发任何请求、不改 title、不发 meta 事件。
func TestGenerateSessionTitleSkipsWhenTitleSet(t *testing.T) {
	uid, _ := setupHistoryTest(t, 18951)
	const sid = "0190d5d0-1234-7000-8000-000titleskip01"
	const wantTitle = "用户已手工改名"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, wantTitle)

	// 重试间隔改小：即便逻辑回归到重试路径也不真 sleep 1 分钟。
	prevInterval := titleRetryInterval
	titleRetryInterval = time.Millisecond
	defer func() { titleRetryInterval = prevInterval }()

	// 计数 LLM 请求：正常路径应在读 title 后立即返回，一次都不请求。
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	prevEmit := onMetaEmit
	var events []metaEvent
	onMetaEmit = func(_ string, m metaEvent) { events = append(events, m) }
	defer func() { onMetaEmit = prevEmit }()

	m := &modelInfo{APIKey: "k", BaseURL: srv.URL, Vendor: "openai", Model: "test"}
	generateSessionTitle(sid, "一些用户消息内容", m)

	if n := calls.Load(); n != 0 {
		t.Errorf("title 非空仍请求了 LLM: %d 次", n)
	}
	if len(events) != 0 {
		t.Errorf("title 非空不应发 meta 事件, got %+v", events)
	}
	if got := sessionTitle(sid); got != wantTitle {
		t.Errorf("title 被改动: got %q, want %q", got, wantTitle)
	}
	t.Logf("✓ title 非空直接退出，未请求 LLM、未发事件、未改 title")
}
