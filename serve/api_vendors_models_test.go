package serve

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
)

// handleListVendorModels：/models 非 2xx 且 model 非空时降级 Probe 的行为。
// 假上游 /models 返回指定状态码（模拟方舟 Plan 端点 401 / 不支持列表 404），
// /chat/completions 返回 200 供 Probe 校验模型名。
func TestListVendorModelsFallbackOnUpstreamStatus(t *testing.T) {
	newUpstream := func(t *testing.T, modelsStatus int, chatStatus int) *httptest.Server {
		t.Helper()
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/models":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(modelsStatus)
				w.Write([]byte(`{"error":{"message":"Required authenticated query context is missing"}}`))
			case "/chat/completions":
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(chatStatus)
				w.Write([]byte(`{"id":"chatcmpl-x","choices":[{"message":{"role":"assistant","content":"ok"}}]}`))
			default:
				t.Errorf("意外请求路径 %s", r.URL.Path)
			}
		}))
	}
	call := func(t *testing.T, srv *httptest.Server, model string) hap.ReplySpec {
		t.Helper()
		a := arg.Acquire()
		defer a.Release()
		a.Set("base_url", srv.URL)
		a.Set("api_key", "sk-test")
		if model != "" {
			a.Set("model", model)
		}
		res := handleListVendorModels(a, nil, httptest.NewRequest("POST", "/api/vendors/0/models/list", nil))
		rep, ok := res.(hap.ReplySpec)
		if !ok {
			t.Fatalf("返回值应为 hap.ReplySpec, 实际 %T", res)
		}
		return rep
	}

	cases := []struct {
		name         string
		modelsStatus int
		chatStatus   int
		model        string
		wantCode     int
	}{
		{"401降级Probe成功", 401, 200, "plan-model", 200},
		{"403降级Probe成功", 403, 200, "plan-model", 200},
		{"404降级Probe成功", 404, 200, "plan-model", 200},
		{"model为空不降级仍报错", 401, 200, "", 503},
		{"真key错误由Probe暴露", 401, 401, "plan-model", 403},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv := newUpstream(t, c.modelsStatus, c.chatStatus)
			defer srv.Close()
			rep := call(t, srv, c.model)
			if rep.Code != c.wantCode {
				t.Errorf("期望 code=%d, 实际 %d (mesg=%q)", c.wantCode, rep.Code, rep.Mesg())
			}
		})
	}
}

// 降级 Probe 走真实 chat 请求：假上游记录收到的 Authorization，确认 key 传递无误
func TestListVendorModelsFallbackSendsAuth(t *testing.T) {
	gotAuth := make(chan string, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models" {
			w.WriteHeader(http.StatusUnauthorized)
			w.Write([]byte(`{"error":{"message":"missing context"}}`))
			return
		}
		gotAuth <- r.Header.Get("Authorization")
		w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()

	a := arg.Acquire()
	defer a.Release()
	a.Set("base_url", srv.URL)
	a.Set("api_key", "sk-fallback-key")
	a.Set("model", "m1")
	res := handleListVendorModels(a, nil, httptest.NewRequest("POST", "/x", nil))
	rep := res.(hap.ReplySpec)
	if rep.Code != http.StatusOK {
		t.Fatalf("期望降级 Probe 返回 200, 实际 %d (mesg=%q)", rep.Code, rep.Mesg())
	}
	select {
	case auth := <-gotAuth:
		if auth != "Bearer sk-fallback-key" {
			t.Errorf("期望 Probe 携带 key, 实际 Authorization=%q", auth)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待 Probe 请求超时")
	}
}
