package serve

import (
	"bytes"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
)

// TestSkillFileAPI 联调验证 skill 附件管理端点：上传/读取/覆盖/删除、
// 防穿越、二进制拒绝、scope 校验与权限。hap 业务错误统一 HTTP 200 + body code。
func TestSkillFileAPI(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()
	hap.WithPanicLogger(func(mesg string, trace []string) {
		t.Logf("PANIC: %s\nTRACE:\n%s", mesg, trace)
	})

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"admin", "x", 1, "Admin")
	adminUID := mustUserID(t, "admin")
	adminDev := bindTestDevice(t, adminUID)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", "x", 0, "Alice")
	aliceDev := bindTestDevice(t, mustUserID(t, "alice"))

	// callJSON 发 JSON 请求并返回 body.code
	callJSON := func(method, path, dev string, body map[string]any) int {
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
			Code int `json:"code"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		return env.Code
	}
	// callRaw 发原始 body 请求并返回 body.code
	callRaw := func(method, path, dev, ctype string, body []byte) int {
		t.Helper()
		req := httptest.NewRequest(method, path, bytes.NewReader(body))
		if ctype != "" {
			req.Header.Set("Content-Type", ctype)
		}
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		var env struct {
			Code int `json:"code"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		return env.Code
	}

	// 准备一个 skill
	if c := callJSON("POST", "/api/skills", adminDev, map[string]any{
		"name": "web-research", "description": "网页调研", "body": "正文",
	}); c != 200 {
		t.Fatalf("新建 skill 失败 code=%d", c)
	}

	// ---------- 上传（含子目录） ----------
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("file", "notes.txt")
	fw.Write([]byte("hello 附件"))
	mw.Close()
	if c := callRaw("POST", "/api/skills/web-research/files?path=docs/notes.txt", adminDev, mw.FormDataContentType(), buf.Bytes()); c != 200 {
		t.Fatalf("上传附件应成功，got code=%d", c)
	}
	data, err := os.ReadFile(filepath.Join(tmp, "skills", "web-research", "docs", "notes.txt"))
	if err != nil || string(data) != "hello 附件" {
		t.Fatalf("附件未正确落盘: err=%v data=%q", err, data)
	}

	// ---------- 读取 ----------
	if c := callJSON("GET", "/api/skills/web-research/files/docs/notes.txt", adminDev, nil); c != 200 {
		t.Fatalf("读取附件应成功，got code=%d", c)
	}
	// 验证内容
	req := httptest.NewRequest("GET", "/api/skills/web-research/files/docs/notes.txt", nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, adminDev)
	var env struct {
		Code int            `json:"code"`
		Data map[string]any `json:"data"`
	}
	json.Unmarshal(rr.Body.Bytes(), &env)
	if s, _ := env.Data["content"].(string); s != "hello 附件" {
		t.Fatalf("附件内容=%q", s)
	}

	// ---------- 覆盖（PUT，JSON body） ----------
	if c := callJSON("PUT", "/api/skills/web-research/files/docs/notes.txt", adminDev, map[string]any{
		"content": "v2 内容",
	}); c != 200 {
		t.Fatalf("覆盖附件应成功，got code=%d", c)
	}
	data, _ = os.ReadFile(filepath.Join(tmp, "skills", "web-research", "docs", "notes.txt"))
	if string(data) != "v2 内容" {
		t.Fatalf("覆盖后内容=%q", data)
	}

	// ---------- PUT 不存在文件应创建（upsert，含多级父目录） ----------
	if c := callJSON("PUT", "/api/skills/web-research/files/new/deep/a.txt", adminDev, map[string]any{
		"content": "新建内容",
	}); c != 200 {
		t.Fatalf("PUT 创建附件应成功，got code=%d", c)
	}
	data, err = os.ReadFile(filepath.Join(tmp, "skills", "web-research", "new", "deep", "a.txt"))
	if err != nil || string(data) != "新建内容" {
		t.Fatalf("新建附件未正确落盘: err=%v data=%q", err, data)
	}
	// 空内容创建
	if c := callJSON("PUT", "/api/skills/web-research/files/empty.txt", adminDev, map[string]any{
		"content": "",
	}); c != 200 {
		t.Errorf("PUT 创建空文件应成功，got %d", c)
	}

	// ---------- 二进制拒绝（NUL 字符） ----------
	bin := filepath.Join(tmp, "skills", "web-research", "blob.bin")
	os.WriteFile(bin, []byte{0x00, 0x01, 0xff}, 0o644)
	if c := callJSON("GET", "/api/skills/web-research/files/blob.bin", adminDev, nil); c != 400 {
		t.Errorf("读取二进制应 400，got %d", c)
	}
	if c := callJSON("PUT", "/api/skills/web-research/files/blob.bin", adminDev, map[string]any{
		"content": "a\x00b",
	}); c != 400 {
		t.Errorf("写入二进制应 400，got %d", c)
	}
	// PUT 指向目录应 400
	if c := callJSON("PUT", "/api/skills/web-research/files/docs", adminDev, map[string]any{
		"content": "x",
	}); c != 400 {
		t.Errorf("PUT 目录应 400，got %d", c)
	}

	// ---------- 防穿越（直接单测 resolveSkillFile；HTTP 层 ServeMux 会清洗 ../ 无法透传） ----------
	for _, bad := range []string{"../../SKILL.md", "/etc/passwd", "../evil.txt", "a/../../escape.txt"} {
		if _, e := resolveSkillFile("", "web-research", bad); e == nil {
			t.Errorf("路径 %q 应被拒绝", bad)
		}
	}
	if _, e := resolveSkillFile("", "../other", "x.txt"); e == nil {
		t.Errorf("非法 skill 名应被拒绝")
	}

	// ---------- 目录拒绝 ----------
	if c := callJSON("GET", "/api/skills/web-research/files/docs", adminDev, nil); c != 400 {
		t.Errorf("读取目录应 400，got %d", c)
	}

	// ---------- scope 校验 ----------
	if c := callJSON("GET", "/api/skills/web-research/files/docs/notes.txt?scope=/no/such/dir", adminDev, nil); c != 400 {
		t.Errorf("不存在的 scope 应 400，got %d", c)
	}
	// 项目分区：先建项目 skill 再读附件
	proj := t.TempDir()
	if c := callJSON("POST", "/api/skills?scope="+proj, adminDev, map[string]any{
		"name": "proj-skill", "description": "项目技能", "body": "x",
	}); c != 200 {
		t.Fatalf("项目 skill 新建失败 code=%d", c)
	}
	var buf2 bytes.Buffer
	mw2 := multipart.NewWriter(&buf2)
	fw2, _ := mw2.CreateFormFile("file", "p.txt")
	fw2.Write([]byte("project"))
	mw2.Close()
	if c := callRaw("POST", "/api/skills/proj-skill/files?path=p.txt&scope="+proj, adminDev, mw2.FormDataContentType(), buf2.Bytes()); c != 200 {
		t.Fatalf("项目分区上传应成功，got code=%d", c)
	}
	if c := callJSON("GET", "/api/skills/proj-skill/files/p.txt?scope="+proj, adminDev, nil); c != 200 {
		t.Errorf("项目分区读取应成功，got %d", c)
	}
	// 全局分区下不存在该 skill 的附件
	if c := callJSON("GET", "/api/skills/proj-skill/files/p.txt", adminDev, nil); c != 404 {
		t.Errorf("全局分区读项目附件应 404，got %d", c)
	}

	// ---------- 权限 ----------
	if c := callJSON("DELETE", "/api/skills/web-research/files/docs/notes.txt", aliceDev, nil); c != 403 {
		t.Errorf("非 admin 删除附件应 403，got %d", c)
	}

	// ---------- 删除 ----------
	if c := callJSON("DELETE", "/api/skills/web-research/files/docs/notes.txt", adminDev, nil); c != 200 {
		t.Fatalf("删除附件应成功，got code=%d", c)
	}
	if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research", "docs", "notes.txt")); !os.IsNotExist(err) {
		t.Errorf("删除后文件应不存在，err=%v", err)
	}
	// 非空目录删除失败
	os.MkdirAll(filepath.Join(tmp, "skills", "web-research", "docs"), 0o755)
	os.WriteFile(filepath.Join(tmp, "skills", "web-research", "docs", "keep.txt"), []byte("x"), 0o644)
	if c := callJSON("DELETE", "/api/skills/web-research/files/docs", adminDev, nil); c != 400 {
		t.Errorf("删除非空目录应 400，got %d", c)
	}

	// ---------- 删除后连带清理向上变空的父目录 ----------
	// new/deep/a.txt 是 new/deep 下唯一文件，删除后两级父目录都应被清掉
	if c := callJSON("DELETE", "/api/skills/web-research/files/new/deep/a.txt", adminDev, nil); c != 200 {
		t.Fatalf("删除深层附件应成功，got code=%d", c)
	}
	for _, d := range []string{"new/deep", "new"} {
		if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research", d)); !os.IsNotExist(err) {
			t.Errorf("目录 %s 应被连带删除，err=%v", d, err)
		}
	}
	// 同级仍有文件时，上溯到该级即停
	os.MkdirAll(filepath.Join(tmp, "skills", "web-research", "docs", "sub"), 0o755)
	os.WriteFile(filepath.Join(tmp, "skills", "web-research", "docs", "sub", "y.txt"), []byte("y"), 0o644)
	os.WriteFile(filepath.Join(tmp, "skills", "web-research", "docs", "keep2.txt"), []byte("k"), 0o644)
	if c := callJSON("DELETE", "/api/skills/web-research/files/docs/sub/y.txt", adminDev, nil); c != 200 {
		t.Fatalf("删除子目录附件应成功，got code=%d", c)
	}
	if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research", "docs", "sub")); !os.IsNotExist(err) {
		t.Errorf("空子目录 docs/sub 应被删除，err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research", "docs")); err != nil {
		t.Errorf("docs 仍有其他文件，应保留，err=%v", err)
	}
	// skill 根目录本身永不被删除
	if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research")); err != nil {
		t.Errorf("skill 根目录应保留，err=%v", err)
	}
}
