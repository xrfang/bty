package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
)

// TestSystemRecommend 联调验证「推荐」接口：GET 返回系统指纹与带已装标记的分组目录，
// POST 生成命令时未知条目返回 400，两个接口都需登录。
func TestSystemRecommend(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12998, tmp)
	register()
	hap.WithPanicLogger(func(mesg string, trace []string) {
		t.Logf("PANIC: %s\nTRACE:\n%s", mesg, trace)
	})

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", "x", 0, "Alice")
	aliceDev := bindTestDevice(t, mustUserID(t, "alice"))

	// call 发请求并返回 (code, data)；body 为 JSON。
	call := func(method, path, dev string, body map[string]any) (int, map[string]any) {
		t.Helper()
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req := httptest.NewRequest(method, path, rd)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		var env struct {
			Code int             `json:"code"`
			Data json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		var data map[string]any
		if len(env.Data) > 0 {
			_ = json.Unmarshal(env.Data, &data) // 错误响应的 data 是空串，不要求是对象
		}
		return env.Code, data
	}

	// ---------- GET：系统指纹 + 分组目录 ----------
	code, data := call("GET", "/api/system/recommend", aliceDev, nil)
	if code != 200 {
		t.Fatalf("推荐目录应成功，got code=%d", code)
	}
	sys, _ := data["system"].(map[string]any)
	if sys == nil {
		t.Fatalf("缺 system: %v", data)
	}
	for _, k := range []string{"distro_id", "manager", "python_path", "python_version"} {
		if _, has := sys[k]; !has {
			t.Errorf("system 缺字段 %q: %v", k, sys)
		}
	}
	groups, _ := data["groups"].([]any)
	if len(groups) != len(recGroups) {
		t.Fatalf("groups 应有 %d 组，got %d", len(recGroups), len(groups))
	}
	total := 0
	for _, g := range groups {
		gm, ok := g.(map[string]any)
		if !ok {
			t.Fatalf("group 形状异常: %v", g)
		}
		for _, k := range []string{"key", "name", "desc", "items"} {
			if _, has := gm[k]; !has {
				t.Errorf("group 缺字段 %q: %v", k, gm)
			}
		}
		items, _ := gm["items"].([]any)
		total += len(items)
		for _, it := range items {
			im, ok := it.(map[string]any)
			if !ok {
				t.Fatalf("item 形状异常: %v", it)
			}
			for _, k := range []string{"id", "name", "desc", "recommended", "installed"} {
				if _, has := im[k]; !has {
					t.Errorf("item 缺字段 %q: %v", k, im)
				}
			}
		}
	}
	if total == 0 {
		t.Fatalf("目录里没有任何条目")
	}

	// ---------- 鉴权 ----------
	if code, _ := call("GET", "/api/system/recommend", "", nil); code != 401 {
		t.Errorf("未登录读推荐目录应 401，got %d", code)
	}
	if code, _ := call("POST", "/api/system/install-command", "", map[string]any{"items": []string{"pandoc"}}); code != 401 {
		t.Errorf("未登录生成命令应 401，got %d", code)
	}

	// ---------- POST：未知条目 ----------
	if code, _ := call("POST", "/api/system/install-command", aliceDev,
		map[string]any{"items": []string{"pandoc", "nope"}}); code != 400 {
		t.Errorf("JSON 数组里的未知条目应 400，got %d", code)
	}
	if code, _ := call("POST", "/api/system/install-command", aliceDev,
		map[string]any{"items": "pandoc,nope"}); code != 400 {
		t.Errorf("逗号分隔串里的未知条目应 400，got %d", code)
	}
	if code, _ := call("POST", "/api/system/install-command", aliceDev,
		map[string]any{"items": []string{}}); code != 400 {
		t.Errorf("空条目列表应 400，got %d", code)
	}
}
