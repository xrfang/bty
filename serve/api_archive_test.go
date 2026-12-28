package serve

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// setupArchiveAPITest 搭建带登录用户的归档 API 测试环境，返回归档根目录与 device。
func setupArchiveAPITest(t *testing.T, login string) (root string, dev string) {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(18941, tmp)
	register()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, 'x', 0, ?)`, login, login)
	uid := mustUserID(t, login)
	clearLoginCacheOnCleanup(t)
	dev = bindTestDevice(t, uid)
	invalidateArchiveCache(login)
	t.Cleanup(func() { invalidateArchiveCache(login) })
	return archiveRoot(login), dev
}

// doArchiveDownload 发起下载请求并返回 recorder（正文为二进制，不走 JSON 解码）。
func doArchiveDownload(t *testing.T, path, dev string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", path, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	return rr
}

// readTarGz 解开 tar.gz 字节流，返回成员名 -> 内容。
func readTarGz(t *testing.T, data []byte) map[string]string {
	t.Helper()
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		t.Fatalf("响应不是合法 gzip: %v", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	files := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("读取 tar 失败: %v", err)
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("读取 tar 成员 %s 失败: %v", h.Name, err)
		}
		files[h.Name] = string(b)
	}
	return files
}

func TestArchiveAPIRoutes(t *testing.T) {
	const login = "archuser"
	root, dev := setupArchiveAPITest(t, login)

	// 空归档：200 + 空 groups + 零统计。
	code, raw, body := apiCall(t, "GET", "/api/archive", "", dev)
	if code != http.StatusOK {
		t.Fatalf("空归档应 200，got %d body=%s", code, body)
	}
	empty := decodeEscapeObject(t, raw)
	if groups, ok := empty["groups"].([]any); !ok || len(groups) != 0 {
		t.Fatalf("空归档 groups 应为空数组: %s", body)
	}
	for _, k := range []string{"days", "sessions", "span_days", "bytes"} {
		if v, ok := empty[k].(float64); !ok || v != 0 {
			t.Fatalf("空归档 %s = %v, want 0: %s", k, empty[k], body)
		}
	}

	const (
		date1 = "2024-03-10"
		date2 = "2024-03-15"
		sidA  = "0190d5d0-0000-7000-8000-00000000000a"
		sidC  = "0190d5d0-0000-7000-8000-00000000000c"
	)
	histA := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"用户消息"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"未打包标题"}]}`,
	}, "\n") + "\n"
	histC := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"打包用户消息"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"打包标题"}]}`,
	}, "\n") + "\n"

	// 未打包日期目录 + 打包日期 tar.gz。
	writeTestFile(t, filepath.Join(root, date1, sidA, "history.jsonl"), histA)
	writeTestFile(t, filepath.Join(root, date1, sidA, "uploads", "a.txt"), "dir-content")
	writeTestArchive(t, root, date2, map[string]string{
		sidC + "/history.jsonl": histC,
		sidC + "/uploads/b.txt": "tar-content",
	})
	invalidateArchiveCache(login)

	// 列表接口：分组与统计。
	code, raw, body = apiCall(t, "GET", "/api/archive", "", dev)
	if code != http.StatusOK {
		t.Fatalf("归档列表应 200，got %d body=%s", code, body)
	}
	data := decodeEscapeObject(t, raw)
	if got, _ := data["dir"].(string); got != root {
		t.Errorf("dir = %q, want %q", got, root)
	}
	for k, want := range map[string]float64{"days": 2, "sessions": 2, "span_days": 6} {
		if got, ok := data[k].(float64); !ok || got != want {
			t.Errorf("%s = %v, want %v", k, data[k], want)
		}
	}
	if b, ok := data["bytes"].(float64); !ok || b <= 0 {
		t.Errorf("bytes = %v, want > 0", data["bytes"])
	}
	var groups []struct {
		Date     string `json:"date"`
		Packed   bool   `json:"packed"`
		Sessions []struct {
			ID    string `json:"id"`
			Title string `json:"title"`
		} `json:"sessions"`
	}
	if err := json.Unmarshal(mustJSON(t, data["groups"]), &groups); err != nil {
		t.Fatalf("decode groups: %v body=%s", err, body)
	}
	if len(groups) != 2 {
		t.Fatalf("groups len = %d, want 2: %s", len(groups), body)
	}
	if groups[0].Date != date2 || !groups[0].Packed || len(groups[0].Sessions) != 1 ||
		groups[0].Sessions[0].ID != sidC || groups[0].Sessions[0].Title != "打包标题" {
		t.Errorf("groups[0] = %+v, want date2/sidC/打包标题", groups[0])
	}
	if groups[1].Date != date1 || groups[1].Packed || len(groups[1].Sessions) != 1 ||
		groups[1].Sessions[0].ID != sidA || groups[1].Sessions[0].Title != "未打包标题" {
		t.Errorf("groups[1] = %+v, want date1/sidA/未打包标题", groups[1])
	}

	// 下载：未打包目录来源（按天现场打包）。
	rr := doArchiveDownload(t, "/api/archive/"+date1+"/download", dev)
	if rr.Code != http.StatusOK {
		t.Fatalf("目录来源下载应 200，got %d body=%s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Errorf("Content-Type = %q, want application/gzip", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != `attachment; filename="`+date1+`.tar.gz"` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	files := readTarGz(t, rr.Body.Bytes())
	if len(files) != 2 {
		t.Fatalf("目录来源 tar 成员 = %v, want 2", files)
	}
	if got := files[date1+"/"+sidA+"/history.jsonl"]; got != histA {
		t.Errorf("history.jsonl 内容不一致: %q", got)
	}
	if got := files[date1+"/"+sidA+"/uploads/a.txt"]; got != "dir-content" {
		t.Errorf("uploads/a.txt 内容 = %q", got)
	}

	// 下载：已打包 tar.gz 来源（直接提供原文件，字节完全一致）。
	rr = doArchiveDownload(t, "/api/archive/"+date2+"/download", dev)
	if rr.Code != http.StatusOK {
		t.Fatalf("打包来源下载应 200，got %d body=%s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/gzip" {
		t.Errorf("Content-Type = %q, want application/gzip", ct)
	}
	if cd := rr.Header().Get("Content-Disposition"); cd != `attachment; filename="`+date2+`.tar.gz"` {
		t.Errorf("Content-Disposition = %q", cd)
	}
	rawTar, err := os.ReadFile(filepath.Join(root, date2+".tar.gz"))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(rr.Body.Bytes(), rawTar) {
		t.Errorf("已打包下载内容应与原 tar.gz 字节一致")
	}
	files = readTarGz(t, rr.Body.Bytes())
	if len(files) != 2 {
		t.Fatalf("打包来源 tar 成员 = %v, want 2", files)
	}
	if got := files[date2+"/"+sidC+"/history.jsonl"]; got != histC {
		t.Errorf("history.jsonl 内容不一致: %q", got)
	}
	if got := files[date2+"/"+sidC+"/uploads/b.txt"]; got != "tar-content" {
		t.Errorf("uploads/b.txt 内容 = %q", got)
	}

	// 非法参数 → 400（JSON 错误体里的 code 字段）。
	for _, p := range []string{
		"/api/archive/2024-3-1/download",
		"/api/archive/not-a-date/download",
	} {
		code, _, body := apiCall(t, "GET", p, "", dev)
		if code != http.StatusBadRequest {
			t.Errorf("非法参数 %s 应 400，got %d body=%s", p, code, body)
		}
	}

	// 不存在的归档日期 → 404。
	code, _, body = apiCall(t, "GET", "/api/archive/2030-01-01/download", "", dev)
	if code != http.StatusNotFound {
		t.Errorf("不存在日期应 404，got %d body=%s", code, body)
	}
}

func TestArchiveRetentionAPI(t *testing.T) {
	const login = "archadmin"
	_, dev := setupArchiveAPITest(t, login)

	// 默认永久保留（0）。
	code, raw, body := apiCall(t, "GET", "/api/archive", "", dev)
	if code != http.StatusOK {
		t.Fatalf("归档列表应 200，got %d body=%s", code, body)
	}
	if got, _ := decodeEscapeObject(t, raw)["retention_days"].(float64); got != 0 {
		t.Errorf("默认 retention_days = %v, want 0", got)
	}

	// 非管理员不可修改。
	code, _, _ = apiCall(t, "POST", "/api/archive/retention", `{"days":100}`, dev)
	if code != http.StatusForbidden {
		t.Errorf("非管理员设置保留策略应 403，got %d", code)
	}

	// 升级为管理员后可修改。
	dbop.Exec(cf.DB(), `UPDATE users SET admin=1 WHERE login=?`, login)

	// 非法天数拒绝（负数）；任意非负整数均可。
	code, _, _ = apiCall(t, "POST", "/api/archive/retention", `{"days":-1}`, dev)
	if code != http.StatusBadRequest {
		t.Errorf("负保留天数应 400，got %d", code)
	}

	for _, days := range []int{100, 30, 200, 400, 0} {
		code, raw, body = apiCall(t, "POST", "/api/archive/retention", `{"days":`+strconv.Itoa(days)+`}`, dev)
		if code != http.StatusOK {
			t.Fatalf("设置 days=%d 应 200，got %d body=%s", days, code, body)
		}
		if got, _ := decodeEscapeObject(t, raw)["retention_days"].(float64); int(got) != days {
			t.Errorf("响应 retention_days = %v, want %d", got, days)
		}
		var stored string
		if err := cf.DB().QueryRow(`SELECT val FROM config WHERE key='sys.backup_keep'`).Scan(&stored); err != nil || stored != strconv.Itoa(days) {
			t.Errorf("config sys.backup_keep = %q (err=%v), want %q", stored, err, strconv.Itoa(days))
		}
		code, raw, body = apiCall(t, "GET", "/api/archive", "", dev)
		if code != http.StatusOK {
			t.Fatalf("读取归档列表应 200，got %d body=%s", code, body)
		}
		if got, _ := decodeEscapeObject(t, raw)["retention_days"].(float64); int(got) != days {
			t.Errorf("列表 retention_days = %v, want %d", got, days)
		}
	}
}

// mustJSON 把 any 重新编码为合法 JSON 字节（用于二次解码）。
func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}
