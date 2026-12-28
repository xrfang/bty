package serve

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"bty/internal"

	"go.xrfang.cn/dbop/v2"
)

// expandHeader：{name} 占位符替换（vars 中存在的替换为值，未出现的保留字面）
func TestExpandHeader(t *testing.T) {
	cases := []struct {
		name string
		tpl  string
		vars map[string]string
		want string
	}{
		{"无花括号原样返回", "User-Agent: bty", map[string]string{"session": "s1"}, "User-Agent: bty"},
		{"vars 为空直接返回", "x-{session}", nil, "x-{session}"},
		{"替换已知变量", "session-{session}", map[string]string{"session": "s1"}, "session-s1"},
		{"未知占位符保留字面", "a-{unknown}-b", map[string]string{"session": "s1"}, "a-{unknown}-b"},
		{"多变量替换", "{a}/{b}", map[string]string{"a": "1", "b": "2"}, "1/2"},
		{"变量值为空串时回退 UUID", "x{session}", map[string]string{"session": ""}, "UUID"},
	}
	for _, c := range cases {
		got := expandHeader(c.tpl, c.vars)
		if c.want == "UUID" { // 哨兵：期望非空 UUID
			if got == "" || strings.Count(got, "-") != 4 {
				t.Errorf("%s: 期望非空 UUID, 实际 %q", c.name, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("%s: 期望 %q, 实际 %q", c.name, c.want, got)
		}
	}
}

// parseExtraHeadersJSON：校验并解析 JSON，只接受合法对象
func TestParseExtraHeadersJSON(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want map[string]string
		err  bool
	}{
		{"空串视为空对象", "", map[string]string{}, false},
		{"空对象", "{}", map[string]string{}, false},
		{"合法对象", `{"a":"b"}`, map[string]string{"a": "b"}, false},
		{"非法 JSON", "oops", nil, true},
		{"数组不接受", `[1,2]`, nil, true},
		{"标量不接受", `"abc"`, nil, true},
		{"尾随 token 不接受", `{"a":"b"}x`, nil, true},
		{"null 解析为空 map", "null", nil, false},
	}
	for _, c := range cases {
		got, err := parseExtraHeadersJSON(c.in)
		if (err != nil) != c.err {
			t.Errorf("%s: 期望 err=%v, 实际 %v", c.name, c.err, err)
			continue
		}
		if !c.err && !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: 期望 %v, 实际 %v", c.name, c.want, got)
		}
	}
}

// decodeExtraHeadersField：db 行中 extra_hdr 列从 JSON 字符串转成 map
func TestDecodeExtraHeadersField(t *testing.T) {
	cases := []struct {
		name string
		row  dbop.Record
		want map[string]string
	}{
		{"无该列", dbop.Record{}, map[string]string{}},
		{"空串", dbop.Record{"extra_hdr": ""}, map[string]string{}},
		{"空对象", dbop.Record{"extra_hdr": "{}"}, map[string]string{}},
		{"合法 JSON", dbop.Record{"extra_hdr": `{"UA":"bty"}`}, map[string]string{"UA": "bty"}},
		{"非法 JSON 回退空", dbop.Record{"extra_hdr": "oops"}, map[string]string{}},
		{"null 回退空", dbop.Record{"extra_hdr": "null"}, map[string]string{}},
	}
	for _, c := range cases {
		decodeExtraHeadersField(c.row)
		got, _ := c.row["extra_hdr"].(map[string]string)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: 期望 %v, 实际 %v", c.name, c.want, got)
		}
	}
}

// newVendorClient：extra_hdr 经 expandHeader 替换 {session} 后注入每个请求
func TestNewVendorClientExpandsSession(t *testing.T) {
	cases := []struct {
		name string
		sid  string
		want string
	}{
		{"有 sid 替换变量", "sid-123", "session-sid-123"},
		{"空 sid 回退 UUID", "", "UUID"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := make(chan http.Header, 1)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/models" {
					t.Errorf("期望请求 /models, 实际 %s", r.URL.Path)
				}
				got <- r.Header
				w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
			}))
			defer srv.Close()

			m := &modelInfo{
				APIKey:  "sk-test",
				BaseURL: srv.URL,
				Vendor:  "test-vendor",
				ExtraHeaders: map[string]string{
					"X-Opencode-Session": "session-{session}",
					"User-Agent":         "bty-extra-hdr-test",
				},
			}
			client, err := newVendorClient(m, c.sid)
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := client.ListModels(ctx); err != nil {
				t.Fatal(err)
			}
			select {
			case h := <-got:
				if strings.HasPrefix(c.want, "session-") {
					if gotH := h.Get("X-Opencode-Session"); gotH != c.want {
						t.Errorf("期望 X-Opencode-Session=%q, 实际 %q", c.want, gotH)
					}
				} else { // UUID 回退：非空且以 UUID 结尾
					gotH := strings.TrimPrefix(h.Get("X-Opencode-Session"), "session-")
					if gotH == "" || strings.Count(gotH, "-") != 4 {
						t.Errorf("期望非空 UUID, 实际 %q", h.Get("X-Opencode-Session"))
					}
				}
				if gotH := h.Get("User-Agent"); gotH != "bty-extra-hdr-test" {
					t.Errorf("期望 User-Agent 注入, 实际 %q", gotH)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("等待请求超时")
			}
		})
	}
}

// newVendorClient：未配置 User-Agent 时注入后端默认 UA（bty 身份 + 版本）
func TestNewVendorClientDefaultUserAgent(t *testing.T) {
	got := make(chan http.Header, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got <- r.Header
		w.Write([]byte(`{"data":[{"id":"test-model"}]}`))
	}))
	defer srv.Close()

	m := &modelInfo{
		APIKey:  "sk-test",
		BaseURL: srv.URL,
		Vendor:  "test-vendor",
		// ExtraHeaders 为空：应注入后端默认 UA
	}
	client, err := newVendorClient(m, "sid-123")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := client.ListModels(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case h := <-got:
		if gotUA := h.Get("User-Agent"); gotUA != "bot.any "+internal.Version() {
			t.Errorf("期望默认 UA %q, 实际 %q", "bot.any "+internal.Version(), gotUA)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("等待请求超时")
	}
}

// getVendor：read+redact+decode 三件套一并完成；create/update 响应走它，
// 必须保证 extra_hdr 在返回时已从 JSON 字符串解码为 map。
func TestGetVendorDecodesExtraHeaders(t *testing.T) {
	cases := []struct {
		name string
		raw  string // 写入 db 的 extra_hdr 原始值
		want map[string]string
	}{
		{"空对象", "{}", map[string]string{}},
		{"空串回退空 map", "", map[string]string{}},
		{"合法 JSON", `{"X-Custom":"v1","Authorization":"Bearer x"}`, map[string]string{"X-Custom": "v1", "Authorization": "Bearer x"}},
		{"非法 JSON 回退空", "oops", map[string]string{}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			tmp := t.TempDir()
			loadConfig(18999, tmp)

			dbop.Exec(cf.DB(),
				`INSERT INTO vendors (name, base_url, api_key, charge_by, extra_hdr) VALUES (?, ?, ?, ?, ?)`,
				"v-"+c.name, "https://example.com", "sk-testtest", "token", c.raw)
			row := dbop.QueryRow(cf.DB(), `SELECT id FROM vendors WHERE name=?`, "v-"+c.name)
			id := row.Int("id")
			if id == 0 {
				t.Fatal("未拿到 vendor id")
			}

			got := getVendor(id)
			eh, ok := got["extra_hdr"].(map[string]string)
			if !ok {
				t.Fatalf("extra_hdr 应为 map[string]string, 实际 %T (%v)", got["extra_hdr"], got["extra_hdr"])
			}
			if !reflect.DeepEqual(eh, c.want) {
				t.Errorf("期望 %v, 实际 %v", c.want, eh)
			}
		})
	}
}
