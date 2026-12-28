package serve

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/openai"
)

func TestNewHTTPError(t *testing.T) {
	tests := []struct {
		name   string
		status int
		body   string
		kind   VendorErrorKind
	}{
		{"rate limit", 429, `{"error":{"code":"rate_limit_exceeded","message":"slow down"}}`, VendorRateLimit},
		{"server", 503, `{"error":{"message":"unavailable"}}`, VendorServer},
		{"bad request", 400, `{"error":{"message":"bad input"}}`, VendorBadRequest},
		{"auth", 401, `{"error":{"message":"bad key"}}`, VendorAuth},
		{"quota code", 429, `{"error":{"code":"insufficient_quota","message":"no credits"}}`, VendorQuota},
		{"quota type", 403, `{"error":{"type":"quota_exceeded","message":"no credits"}}`, VendorQuota},
		{"payment required", 402, ``, VendorQuota},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := newHTTPError(tt.status, http.Header{}, []byte(tt.body))
			if got.Kind != tt.kind {
				t.Fatalf("kind=%v want=%v (%+v)", got.Kind, tt.kind, got)
			}
		})
	}
}

func TestClassifyEmitErrorThroughActWrapper(t *testing.T) {
	base := &VendorError{Kind: VendorTransport, Err: io.ErrUnexpectedEOF}
	err := act.Wrap(base)
	got := classifyEmitError(err, nil)
	if got.Kind != VendorTransport {
		t.Fatalf("kind=%v want transport", got.Kind)
	}
}

func TestClassifyEmitErrorSpecialTypes(t *testing.T) {
	if got := classifyEmitError(openai.IdleTimeoutError(time.Minute), nil); got.Kind != VendorIdleTimeout {
		t.Fatalf("idle kind=%v", got.Kind)
	}
	if got := classifyEmitError(context.Canceled, nil); got.Kind != VendorCanceled {
		t.Fatalf("upstream cancel kind=%v", got.Kind)
	}
	if got := classifyEmitError(context.Canceled, context.Canceled); got.Kind != VendorCanceled {
		t.Fatalf("local cancel kind=%v", got.Kind)
	}
	if got := classifyEmitError(openai.ErrAbnormalResponse, nil); got.Kind != VendorTransport {
		t.Fatalf("abnormal kind=%v", got.Kind)
	}
	if got := classifyEmitError(errors.New("unknown"), nil); got.Kind != VendorUnknown {
		t.Fatalf("unknown kind=%v", got.Kind)
	}
}

func TestPlanChatRetry(t *testing.T) {
	tests := []struct {
		name  string
		err   error
		local error
		retry bool
		class string
	}{
		{"transport", &VendorError{Kind: VendorTransport}, nil, true, "transport"},
		{"rate limit", &VendorError{Kind: VendorRateLimit}, nil, true, "rate-limit"},
		{"server", &VendorError{Kind: VendorServer}, nil, true, "server"},
		{"idle", &VendorError{Kind: VendorIdleTimeout}, nil, true, "idle-timeout"},
		{"upstream cancel", &VendorError{Kind: VendorCanceled}, nil, true, "canceled"},
		{"quota", &VendorError{Kind: VendorQuota}, nil, false, "quota"},
		{"bad request", &VendorError{Kind: VendorBadRequest}, nil, false, "bad-request"},
		{"auth", &VendorError{Kind: VendorAuth}, nil, false, "auth"},
		{"unknown", &VendorError{Kind: VendorUnknown}, nil, false, "unknown"},
		{"local cancel", &VendorError{Kind: VendorTransport}, context.Canceled, false, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var tr chatRetryTracker
			got := tr.plan(tt.err, tt.local)
			if got.Retry != tt.retry || got.Class != tt.class {
				t.Fatalf("plan=%+v want retry=%v class=%q", got, tt.retry, tt.class)
			}
			if tt.local != nil && tr.total != 0 {
				t.Fatalf("本地取消不应计入重试次数: %+v", tr)
			}
		})
	}
}

func TestChatRetryTrackerExponentialBackoff(t *testing.T) {
	var tr chatRetryTracker
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second}
	for i, d := range want {
		got := tr.plan(&VendorError{Kind: VendorTransport}, nil)
		if !got.Retry || got.Delay != d {
			t.Fatalf("第 %d 次重试=%+v want delay=%v", i+1, got, d)
		}
	}
	for range 10 {
		if got := tr.plan(&VendorError{Kind: VendorServer}, nil); !got.Retry || got.Delay != 32*time.Second {
			t.Fatalf("持续重试应保持 32 秒封顶: %+v", got)
		}
	}
}

func TestChatRetryAfterDoesNotOverrideBackoff(t *testing.T) {
	var tr chatRetryTracker
	if got := tr.plan(&VendorError{Kind: VendorRateLimit, RetryAfter: time.Hour}, nil); got.Delay != time.Second {
		t.Fatalf("delay=%v want 1s", got.Delay)
	}
}

func TestClassifyingTransport(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = io.WriteString(w, `{"error":{"code":"rate_limit_exceeded","message":"slow"}}`)
	}))
	defer srv.Close()

	client := newClassifiedHTTPClient(time.Minute)
	resp, err := client.Get(srv.URL)
	if resp != nil {
		resp.Body.Close()
	}
	if err == nil {
		t.Fatal("expected error")
	}
	var ve *VendorError
	if !errors.As(err, &ve) {
		t.Fatalf("error is not VendorError: %T %v", err, err)
	}
	if ve.Kind != VendorRateLimit || ve.RetryAfter != 7*time.Second {
		t.Fatalf("unexpected vendor error: %+v", ve)
	}
}

func TestClassifyingBodyReadError(t *testing.T) {
	body := &classifyingBody{ReadCloser: io.NopCloser(errorReader{})}
	_, err := body.Read(make([]byte, 1))
	var ve *VendorError
	if !errors.As(err, &ve) || ve.Kind != VendorTransport {
		t.Fatalf("unexpected read error: %T %v", err, err)
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestChatRetryAsk(t *testing.T) {
	msg := chatRetryAsk("transport", "stream error", 2)
	if msg.Role != "user" || msg.Origin != "auto-retry" || len(msg.Content) != 1 {
		t.Fatalf("unexpected recovery message: %+v", msg)
	}
	for _, want := range []string{"自动恢复", "transport", "第 2 次", "不要重复已完成的工具调用"} {
		if !strings.Contains(msg.Content[0].Text, want) {
			t.Fatalf("recovery message missing %q: %q", want, msg.Content[0].Text)
		}
	}
}

func TestChatRetryAskHistoryShape(t *testing.T) {
	msgs := []openai.Message{openai.UserText("original"), chatRetryAsk("transport", "x", 1)}
	if msgs[1].Role != "user" {
		t.Fatalf("恢复消息应为 user 角色: %+v", msgs)
	}
	if msgs[1].Origin == "" {
		t.Fatal("恢复消息必须带 Origin 以避免广播")
	}
}

func TestEmitChatErrorUpstreamCancel(t *testing.T) {
	sink := newSessionSink("test-upstream-cancel")
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()
	emitChatError(sink, &VendorError{Kind: VendorCanceled, RequestID: "req-1", Message: "upstream stopped"}, 25, 0)
	var ce chatError
	if !w.find("error", &ce) {
		t.Fatal("missing error card")
	}
	if ce.Type != "server" || ce.Title != "上游服务连接中断，已自动恢复仍失败" || ce.ReqID != "req-1" {
		t.Fatalf("上游取消被误分类: %+v", ce)
	}
}

func TestEmitChatErrorThroughActWrapper(t *testing.T) {
	sink := newSessionSink("test-act-wrapped")
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()
	// 真实路径：SDK 的 emit 在 defer 里 act.Wrap(err)，act.Error 无 Unwrap。
	wrapped := act.Wrap(&VendorError{Kind: VendorCanceled, RequestID: "req-9", Message: "upstream stopped"})
	emitChatError(sink, wrapped, 25, 0)
	var ce chatError
	if !w.find("error", &ce) {
		t.Fatal("missing error card")
	}
	if ce.Type != "server" || ce.Title != "上游服务连接中断，已自动恢复仍失败" || ce.ReqID != "req-9" {
		t.Fatalf("act 包装后结构化分类/request_id 丢失: %+v", ce)
	}
}
func TestEmitChatErrorUnwrapsActError(t *testing.T) {
	sink := newSessionSink("test-act-unwrap")
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()
	emitChatError(sink, act.Wrap(&VendorError{Kind: VendorRateLimit, RequestID: "req-9", Message: "slow down"}), 25, 0)
	var ce chatError
	if !w.find("error", &ce) {
		t.Fatal("missing error card")
	}
	if ce.Type != "rate_limit" || ce.ReqID != "req-9" {
		t.Fatalf("act 包装后限流分类/request_id 丢失: %+v", ce)
	}
}

func TestEmitChatErrorTruncatedThroughActWrapper(t *testing.T) {
	sink := newSessionSink("test-truncated-act")
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()
	// 真实路径：SDK 的 emit 在 defer 里 act.Wrap(err)，act.Error 无 Unwrap，
	// 所以 errors.Is(err, openai.ErrMaxRoundsExceeded) 永远为假。
	wrapped := act.Wrap(openai.ErrMaxRoundsExceeded)
	emitChatError(sink, wrapped, 25, 2)
	var ce chatError
	if !w.find("error", &ce) {
		t.Fatal("missing error card")
	}
	if ce.Type != "truncated" || ce.Title != "输出截断重试次数用尽" {
		t.Fatalf("act 包装后截断分类丢失: %+v", ce)
	}
}

func TestEmitChatErrorMaxRoundsWithoutLengthRetry(t *testing.T) {
	sink := newSessionSink("test-max-rounds-act")
	w := &recWriter{}
	unsub := sink.Subscribe(w)
	defer unsub()
	emitChatError(sink, act.Wrap(openai.ErrMaxRoundsExceeded), 25, 0)
	var ce chatError
	if !w.find("error", &ce) {
		t.Fatal("missing error card")
	}
	if ce.Type != "max_calls" {
		t.Fatalf("无 length 重试时不应报截断，实际 type=%q: %+v", ce.Type, ce)
	}
}

func TestTruncateChatLogErr(t *testing.T) {
	if got := truncateChatLogErr(errors.New(strings.Repeat("x", 1024))); len(got) != 515 {
		t.Fatalf("日志错误未截断: %d", len(got))
	}
	if got := truncateChatLogErr(nil); got != "" {
		t.Fatalf("nil error = %q", got)
	}
}

func TestCancelByUserMarker(t *testing.T) {
	sid := "test-cancel-by-user"
	ctx, cancel := context.WithCancel(context.Background())
	id := Register(sid, cancel)
	defer Unregister(sid, id)
	if IsUserCanceled(sid, id) {
		t.Fatal("new run should not be user-canceled")
	}
	if !CancelByUser(sid) {
		t.Fatal("CancelByUser should find registered run")
	}
	if !IsUserCanceled(sid, id) {
		t.Fatal("user cancel marker not set")
	}
	if !errors.Is(ctx.Err(), context.Canceled) {
		t.Fatal("context should be canceled")
	}
}

func TestVendorErrorFeedsErrCategory(t *testing.T) {
	tests := []struct {
		status     int
		body, want string
	}{
		{429, `{"error":{"message":"slow"}}`, "rate_limit"},
		{401, `{"error":{"message":"bad key"}}`, "auth"},
		{503, `{"error":{"message":"down"}}`, "server"},
		{402, `{"error":{"message":"empty"}}`, "quota"},
	}
	for _, tt := range tests {
		h := http.Header{"X-Request-Id": {"req-123"}}
		e := newHTTPError(tt.status, h, []byte(tt.body))
		got, _, msg := errCategoryFromVendor(e)
		if got != tt.want || msg != "slow" && tt.status == 429 || e.RequestID != "req-123" {
			t.Fatalf("status=%d category=%q msg=%q request=%q", tt.status, got, msg, e.RequestID)
		}
	}
}

func TestVendorErrorBoundsAndFallbacks(t *testing.T) {
	e := newHTTPError(502, http.Header{"X-Request-Id": {"header-id"}}, []byte(strings.Repeat("x", 1<<20)))
	if len([]rune(e.Message)) > vendorMessageMaxRunes || e.RequestID != "header-id" {
		t.Fatalf("unbounded message or missing request id: %d %q", len([]rune(e.Message)), e.RequestID)
	}
	e = newHTTPError(429, http.Header{}, []byte(`{"code":1113,"msg":"余额不足","request_id":"body-id"}`))
	if e.Code != "1113" || e.Message != "余额不足" || e.RequestID != "body-id" {
		t.Fatalf("top-level fallback failed: %+v", e)
	}
	if got := newHTTPError(408, nil, nil).Kind; got != VendorTransport {
		t.Fatalf("408 kind=%v", got)
	}
	if got := newHTTPError(502, nil, []byte("<html>bad gateway</html>")); got.Kind != VendorServer || got.Message != "<html>bad gateway</html>" {
		t.Fatalf("non-json fallback: %+v", got)
	}
}

func TestVendorRetryBudgetBoundaries(t *testing.T) {
	var tr chatRetryTracker
	if got := tr.plan(&VendorError{Kind: VendorRateLimit, RetryAfter: time.Hour}, nil); got.Delay != time.Second {
		t.Fatalf("retry-after=%v", got.Delay)
	}
	var authTr chatRetryTracker
	if got := authTr.plan(&VendorError{Kind: VendorAuth}, nil); got.Retry {
		t.Fatal("auth retried")
	}
	var nilTr chatRetryTracker
	if got := nilTr.plan(nil, nil); got.Retry {
		t.Fatal("nil retried")
	}
	base := errors.New("upstream")
	got := classifyEmitError(base, context.Canceled)
	if !errors.Is(got, base) || !errors.Is(got, context.Canceled) {
		t.Fatalf("lost original cancel error: %v", got)
	}
}

func TestErrCategoryHistoryIdxError(t *testing.T) {
	raw := "invalid character '{' after top-level value"
	typ, title, msg := errCategory(raw, 25)
	if typ != "server" {
		t.Fatalf("type=%q want server", typ)
	}
	if title == "" || title == "请求失败" {
		t.Fatalf("title=%q 未识别为历史索引异常", title)
	}
	if msg == raw {
		t.Fatalf("msg 未给出可读提示: %q", msg)
	}
}

func TestIsHistoryIdxError(t *testing.T) {
	yes := []string{
		"invalid character '{' after top-level value",
		"unexpected end of JSON input",
	}
	for _, raw := range yes {
		if !isHistoryIdxError(raw) {
			t.Fatalf("应识别为历史索引错误: %q", raw)
		}
	}
	no := []string{
		"HTTP 503: upstream unavailable",
		"rate limit exceeded",
		"context deadline exceeded",
	}
	for _, raw := range no {
		if isHistoryIdxError(raw) {
			t.Fatalf("不应识别为历史索引错误: %q", raw)
		}
	}
}
