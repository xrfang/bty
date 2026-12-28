package serve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/openai"
)

const (
	chatIdleTimeout       = 180 * time.Second
	chatRetryMaxDelay     = 32 * time.Second
	vendorMessageMaxRunes = 512
)

// VendorErrorKind 是跨供应商归一化后的错误类别。重试策略只依赖它，
// 不依赖任何供应商的文案或 stack trace。
type VendorErrorKind int

const (
	VendorUnknown VendorErrorKind = iota
	VendorRateLimit
	VendorServer
	VendorTransport
	VendorIdleTimeout
	VendorCanceled
	VendorQuota
	VendorBadRequest
	VendorAuth
)

func (k VendorErrorKind) String() string {
	switch k {
	case VendorRateLimit:
		return "rate-limit"
	case VendorServer:
		return "server"
	case VendorTransport:
		return "transport"
	case VendorIdleTimeout:
		return "idle-timeout"
	case VendorCanceled:
		return "canceled"
	case VendorQuota:
		return "quota"
	case VendorBadRequest:
		return "bad-request"
	case VendorAuth:
		return "auth"
	default:
		return "unknown"
	}
}

// VendorError 保留结构化错误信息与原始错误链。Err 供 errors.Is/As 使用。
type VendorError struct {
	Kind       VendorErrorKind
	StatusCode int
	Code       string
	Type       string
	Message    string
	RequestID  string
	RetryAfter time.Duration
	Err        error
}

func (e *VendorError) Error() string {
	if e == nil {
		return "<nil>"
	}
	parts := []string{"vendor " + e.Kind.String()}
	if e.StatusCode != 0 {
		parts = append(parts, "status="+strconv.Itoa(e.StatusCode))
	}
	if e.Code != "" {
		parts = append(parts, "code="+e.Code)
	}
	if e.Message != "" {
		parts = append(parts, truncateRunes(e.Message, vendorMessageMaxRunes))
	}
	if e.RequestID != "" {
		parts = append(parts, "request_id="+e.RequestID)
	}
	if e.Err != nil {
		parts = append(parts, truncateRunes(e.Err.Error(), vendorMessageMaxRunes))
	}
	return strings.Join(parts, ": ")
}

func (e *VendorError) Unwrap() error { return e.Err }

// classifyingTransport 在 HTTP 边界把错误转成 VendorError：
//   - 非 200：状态码 + JSON error.code/type/message + Retry-After
//   - 网络错误：保留 net.Error / syscall 错误链
//   - 流式读取错误：由 classifyingBody 转成 VendorError
//
// 这样上层分类器不需要搜索 "429"、"connection reset" 等字符串。
type classifyingTransport struct {
	base http.RoundTripper
}

func (t *classifyingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	base := t.base
	if base == nil {
		base = http.DefaultTransport
	}
	resp, err := base.RoundTrip(req)
	if err != nil {
		return nil, newTransportError(err)
	}
	if resp.StatusCode >= 400 {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		_ = resp.Body.Close()
		if readErr != nil {
			return nil, newTransportError(readErr)
		}
		return nil, newHTTPError(resp.StatusCode, resp.Header, body)
	}
	resp.Body = &classifyingBody{ReadCloser: resp.Body}
	return resp, nil
}

type classifyingBody struct {
	io.ReadCloser
}

func (b *classifyingBody) Close() error {
	if err := b.ReadCloser.Close(); err != nil {
		return newTransportError(err)
	}
	return nil
}

func (b *classifyingBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		return n, newTransportError(err)
	}
	return n, err
}

func newClassifiedHTTPClient(idle time.Duration) *http.Client {
	base := openai.NewHTTPClientWithIdleTimeout(idle)
	base.Transport = &classifyingTransport{base: base.Transport}
	return base
}

func newTransportError(err error) *VendorError {
	kind := VendorTransport
	switch {
	case errors.Is(err, context.Canceled):
		kind = VendorCanceled
	case errors.Is(err, context.DeadlineExceeded):
		kind = VendorIdleTimeout
	}
	if _, ok := errors.AsType[openai.IdleTimeoutError](err); ok {
		kind = VendorIdleTimeout
	}
	return &VendorError{Kind: kind, Err: err}
}

type vendorErrorBody struct {
	Error struct {
		Code    json.RawMessage `json:"code"`
		Type    json.RawMessage `json:"type"`
		Message string          `json:"message"`
	} `json:"error"`
	Message   string          `json:"message"`
	Code      json.RawMessage `json:"code"`
	Msg       string          `json:"msg"`
	RequestID string          `json:"request_id"`
}

// quotaCodes 是已知的额度/计费错误码。只匹配结构化 code/type，不扫描文案。
// 供应商新增码时在这里补充，并由测试固定行为。
var quotaCodes = map[string]bool{
	"insufficient_quota":   true,
	"insufficient_quota_2": true,
	"quota_exceeded":       true,
	"quota_exhausted":      true,
	"insufficient_balance": true,
	"insufficient_credits": true,
	"credit_exhausted":     true,
	"billing_hard_limit":   true,
}

func newHTTPError(status int, header http.Header, body []byte) *VendorError {
	e := &VendorError{StatusCode: status, Message: truncateRunes(strings.TrimSpace(string(body)), vendorMessageMaxRunes), RequestID: header.Get("x-request-id")}
	var parsed vendorErrorBody
	if json.Unmarshal(body, &parsed) == nil {
		e.Code = rawString(parsed.Error.Code)
		e.Type = rawString(parsed.Error.Type)
		if e.Code == "" {
			e.Code = rawString(parsed.Code)
		}
		if e.RequestID == "" {
			e.RequestID = parsed.RequestID
		}
		if parsed.Error.Message != "" {
			e.Message = parsed.Error.Message
		} else if parsed.Message != "" {
			e.Message = parsed.Message
		} else if parsed.Msg != "" {
			e.Message = parsed.Msg
		}
	}
	if e.Message == "" {
		e.Message = http.StatusText(status)
	}
	e.Message = truncateRunes(e.Message, vendorMessageMaxRunes)
	e.RetryAfter = parseRetryAfter(header.Get("Retry-After"))

	switch {
	case status == http.StatusPaymentRequired:
		e.Kind = VendorQuota
	case quotaCodes[strings.ToLower(e.Code)] || quotaCodes[strings.ToLower(e.Type)]:
		e.Kind = VendorQuota
	case status == http.StatusTooManyRequests:
		e.Kind = VendorRateLimit
	case status >= 500 && status <= 599:
		e.Kind = VendorServer
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		e.Kind = VendorAuth
	case status == http.StatusRequestTimeout:
		e.Kind = VendorTransport
	case status >= 400 && status <= 499:
		e.Kind = VendorBadRequest
	default:
		e.Kind = VendorUnknown
	}
	return e
}

func rawString(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var n json.Number
	if json.Unmarshal(raw, &n) == nil {
		return n.String()
	}
	return ""
}

func parseRetryAfter(v string) time.Duration {
	v = strings.TrimSpace(v)
	if v == "" {
		return 0
	}
	if secs, err := strconv.Atoi(v); err == nil {
		if secs < 0 {
			return 0
		}
		return time.Duration(secs) * time.Second
	}
	if when, err := http.ParseTime(v); err == nil {
		if d := time.Until(when); d > 0 {
			return d
		}
	}
	return 0
}

// stripActWrapper 去掉 SDK 的 act.Error 包装。act.Error 没有 Unwrap，
// 会阻断 errors.As/Is，但它提供 Raw() 可以继续向下判断。trace 由调用方日志保留。
func stripActWrapper(err error) error {
	for range 8 {
		if err == nil {
			return nil
		}
		var wrapped act.Error
		if !errors.As(err, &wrapped) {
			return err
		}
		next := wrapped.Raw()
		if next == err {
			return err
		}
		err = next
	}
	return nil
}

func classifyEmitError(err error, localCtxErr error) *VendorError {
	if localCtxErr != nil {
		return &VendorError{Kind: VendorCanceled, Err: errors.Join(localCtxErr, err)}
	}
	err = stripActWrapper(err)
	if err == nil {
		return &VendorError{Kind: VendorUnknown}
	}
	if vendorErr, ok := errors.AsType[*VendorError](err); ok {
		return vendorErr
	}
	if _, ok := errors.AsType[openai.IdleTimeoutError](err); ok {
		return &VendorError{Kind: VendorIdleTimeout, Err: err}
	}
	if errors.Is(err, context.Canceled) {
		return &VendorError{Kind: VendorCanceled, Err: err}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return &VendorError{Kind: VendorIdleTimeout, Err: err}
	}
	if errors.Is(err, openai.ErrAbnormalResponse) {
		return &VendorError{Kind: VendorTransport, Err: err}
	}
	if errors.Is(err, openai.ErrMaxRoundsExceeded) {
		return &VendorError{Kind: VendorBadRequest, Err: err}
	}
	return &VendorError{Kind: VendorUnknown, Err: err}
}

type chatRetryPlan struct {
	Retry  bool
	Delay  time.Duration
	Class  string
	Detail string
}

// chatRetryMaxDelayFor 判断错误类型是否可重试。
func chatRetryMaxDelayFor(kind VendorErrorKind) time.Duration {
	switch kind {
	case VendorRateLimit, VendorServer, VendorTransport, VendorIdleTimeout, VendorCanceled:
		return chatRetryMaxDelay
	default:
		return 0
	}
}

type chatRetryTracker struct {
	total int
}

// plan 只依赖结构化 VendorErrorKind。未知错误安全默认不重试；
// 本地 ctx 取消是用户/系统主动停止，直接返回且不消耗重试次数。
func (t *chatRetryTracker) plan(err error, localCtxErr error) chatRetryPlan {
	if localCtxErr != nil {
		return chatRetryPlan{}
	}
	classified := classifyEmitError(err, nil)
	plan := chatRetryPlan{Class: classified.Kind.String(), Detail: classified.Error()}
	if chatRetryMaxDelayFor(classified.Kind) == 0 {
		return plan
	}
	t.total++
	plan.Retry = true
	plan.Delay = time.Second << min(t.total-1, 5)
	return plan
}

// chatRetryAsk 构造恢复指令。SDK 失败前已把原 ask / assistant / tool 落盘，
// 因此不能重发原 ask（会重复 user 消息和工具调用），只追加一条续跑指令。
func chatRetryAsk(class, detail string, attempt int) openai.Message {
	runes := []rune(detail)
	if len(runes) > 400 {
		detail = string(runes[:400])
	}
	text := fmt.Sprintf(`[自动恢复] 上一次模型请求因 %s 失败（第 %d 次自动恢复）。错误摘要：%s
请从当前历史进度继续完成任务；先核实最后一步是否已执行，不要重复已完成的工具调用。若相同错误再次出现，停止重试并报告。`, class, attempt, detail)
	msg := openai.UserText(text)
	msg.Origin = "auto-retry"
	return msg
}
