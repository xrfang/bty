package serve

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/goup"
	"go.xrfang.cn/openai"
)

func TestValidUploadName(t *testing.T) {
	pass := []string{
		"report.pdf",
		"a1b2c3d4.png",
		"中文 文件.log",
		"archive.tar.gz",
	}
	for _, name := range pass {
		if !validUploadName(name) {
			t.Errorf("validUploadName(%q) = false, want true", name)
		}
	}
	fail := []string{
		"",
		"../etc/passwd",
		"a/b.png",
		"a\\b.png",
		".hidden",
		"a..b",
		"name\twith\ttab",
	}
	for _, name := range fail {
		if validUploadName(name) {
			t.Errorf("validUploadName(%q) = true, want false", name)
		}
	}
}

// uploadTestEnv 为 /upload 集成测试准备最小环境。
// 注意：会修改全局 cf，因此本测试不能与依赖不同 cf 的测试并行运行。
type uploadTestEnv struct {
	tmp string
	uid uint64
	sid string
	dev string
	h   *goup.Handler
}

func setupUploadTest(t *testing.T) *uploadTestEnv {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(9999, tmp)
	loginCache = sync.Map{}
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name)
		VALUES (?, ?, ?, ?)`, "tester", "x", 1, "Tester")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "tester")
	if row == nil {
		t.Fatal("failed to create test user")
	}
	uid := row.Uint("id")
	loginCache.Store(uid, "tester")

	sid := "0190d5d0-1234-7000-8000-000000000abc"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title)
		VALUES (?, ?, ?)`, sid, uid, "test")

	dev := bindTestDevice(t, uid)

	cfg := &goup.Config{
		Store:  workDir,
		Queue:  filepath.Join(workDir, ".goup_queue"),
		Limit:  uploadLimit(),
		Chunk:  UploadChunk,
		Check:  true,
		Verify: true,
		Conns:  UploadConns,
		Iso:    true,
		CORS:   true,
	}
	h, err := goup.NewHandler(cfg)
	if err != nil {
		t.Fatalf("new goup handler: %v", err)
	}
	h.OnBeforeUpload(uploadBeforeUpload).
		OnAfterUpload(uploadAfterUpload)

	return &uploadTestEnv{tmp: tmp, uid: uid, sid: sid, dev: dev, h: h}
}

func (e *uploadTestEnv) uploadURL(name string, md5 string, cnt, idx, size int) string {
	return fmt.Sprintf("/upload?name=%s&t=%s%%2F%s&md5=%s&cnt=%d&idx=%d&size=%d",
		name, LoginOf(e.uid), e.sid, md5, cnt, idx, size)
}

func (e *uploadTestEnv) doUpload(t *testing.T, name, md5 string, cnt, idx, size int, body []byte, dev, contentType string) *goup.Reply {
	t.Helper()
	req := httptest.NewRequest("POST", e.uploadURL(name, md5, cnt, idx, size), bytes.NewReader(body))
	req.Header.Set("Content-Type", contentType)
	rr := httptest.NewRecorder()
	// 经 device 中间件：与生产链路的认证环节一致
	serveDevice(e.h, rr, req, dev)

	var resp goup.Reply
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	return &resp
}

func (e *uploadTestEnv) doVerify(t *testing.T, name, md5, dev string) *goup.Reply {
	t.Helper()
	// verify 请求按 goup 规范应使用 form-urlencoded 且不带 file body
	return e.doUpload(t, name, md5, 1, 1, 0, nil, dev, "application/x-www-form-urlencoded")
}

func TestUploadSingleChunk(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "report.pdf"

	// 第 1 步：上传文件片
	resp := env.doUpload(t, name, md5Hex, 1, 1, len(body), body, env.dev, "application/octet-stream")
	if resp.Code != 100 {
		t.Fatalf("chunk upload: code=%d, want 100, mesg=%s", resp.Code, resp.Mesg)
	}

	// 第 2 步：verify 请求
	resp = env.doVerify(t, name, md5Hex, env.dev)
	if resp.Code != 200 {
		t.Fatalf("verify: code=%d, want 200, mesg=%s", resp.Code, resp.Mesg)
	}
	data, ok := resp.Data.(map[string]any)
	if !ok {
		t.Fatalf("response data type: %T", resp.Data)
	}
	dst := filepath.Join(workDir, "users", LoginOf(env.uid), env.sid, "uploads", name)
	if data["path"] != dst {
		t.Errorf("path=%v, want %s", data["path"], dst)
	}

	if _, err := os.Stat(dst); err != nil {
		t.Errorf("uploaded file missing: %v", err)
	}
}

func TestUploadBadMD5(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	name := "report.pdf"

	resp := env.doUpload(t, name, "00000000000000000000000000000000", 1, 1, len(body), body, env.dev, "application/octet-stream")
	if resp.Code != 400 {
		t.Fatalf("expected 400, got %d, mesg=%s", resp.Code, resp.Mesg)
	}
}

func TestUploadNoAuth(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "report.pdf"

	resp := env.doUpload(t, name, md5Hex, 1, 1, len(body), body, "", "application/octet-stream")
	if resp.Code != 403 {
		t.Fatalf("expected 403, got %d, mesg=%s", resp.Code, resp.Mesg)
	}
}

func TestUploadCrossUser(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "report.pdf"

	otherDev := bindTestDevice(t, 999)
	loginCache.Store(uint64(999), "other-user")
	resp := env.doUpload(t, name, md5Hex, 1, 1, len(body), body, otherDev, "application/octet-stream")
	if resp.Code != 403 {
		t.Fatalf("expected 403, got %d, mesg=%s", resp.Code, resp.Mesg)
	}
}

func TestUploadForeignSession(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "report.pdf"

	// 文件名不再携带 sid，越权攻击面收窄为 session 归属：t=<他人 session> 必须被拒。
	foreignSid := "0190d5d0-1234-7000-8000-000000000def"
	url := fmt.Sprintf("/upload?name=%s&t=%d%%2F%s&md5=%s&cnt=1&idx=1&size=%d",
		name, env.uid, foreignSid, md5Hex, len(body))
	req := httptest.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	rr := httptest.NewRecorder()
	serveDevice(env.h, rr, req, env.dev)
	var resp goup.Reply
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Code != 403 {
		t.Fatalf("foreign session: expected 403, got %d, mesg=%s", resp.Code, resp.Mesg)
	}
}

func md5Hex(b []byte) string {
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// ========== image mime 分类测试 ==========

func TestMimeByExt(t *testing.T) {
	cases := map[string]string{
		".png":  "image/png",
		".jpg":  "image/jpeg",
		".jpeg": "image/jpeg",
		".webp": "image/webp",
		".gif":  "image/gif",
		".txt":  "application/octet-stream",
		"":      "application/octet-stream",
	}
	for ext, want := range cases {
		if got := mimeByExt(ext); got != want {
			t.Errorf("mimeByExt(%q) = %q, want %q", ext, got, want)
		}
	}
}

func TestAllowedImageMime(t *testing.T) {
	pass := []string{"image/png", "image/jpeg", "image/webp", "image/gif"}
	for _, m := range pass {
		if !allowedImageMime(m) {
			t.Errorf("allowedImageMime(%q) = false, want true", m)
		}
	}
	fail := []string{"application/octet-stream", "text/plain", "image/svg+xml"}
	for _, m := range fail {
		if allowedImageMime(m) {
			t.Errorf("allowedImageMime(%q) = true, want false", m)
		}
	}
}

func TestResolveImagePath(t *testing.T) {
	loginCache = sync.Map{}
	loginCache.Store(uint64(1), "test-login")
	uid := uint64(1)
	sid := "0190d5d0-1234-7000-8000-000000000abc"
	uploadsBase := filepath.Join(workDir, "users", "test-login", sid, "uploads")

	// 合法引用：返回 uploads 目录下的规范路径
	path, err := resolveImagePath(uid, sid, "img_a1b2c3d4.png")
	if err != nil {
		t.Fatalf("resolveImagePath valid: %v", err)
	}
	if path != filepath.Join(uploadsBase, "img_a1b2c3d4.png") {
		t.Errorf("unexpected path: %s", path)
	}

	// 路径穿越：relpath 含 ../ 必须被拒
	for _, evil := range []string{
		"../evil.png",
		"sub/../../evil.png",
		"/etc/passwd",
		"..%2F..%2Fevil.png",
		"",
	} {
		if _, err := resolveImagePath(uid, sid, evil); err == nil {
			t.Errorf("expected error for relpath %q", evil)
		}
	}
}

func TestUploadWithSidOnlyToken(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "report.pdf"

	// 用 t=<sid> 而不是 t=<login>/<sid>
	url := fmt.Sprintf("/upload?name=%s&t=%s&md5=%s&cnt=1&idx=1&size=%d", name, env.sid, md5Hex, len(body))
	req := httptest.NewRequest("POST", url, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/octet-stream")
	rr := httptest.NewRecorder()
	serveDevice(env.h, rr, req, env.dev)
	var resp goup.Reply
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if resp.Code != 100 {
		t.Fatalf("expected 100, got %d %s", resp.Code, resp.Mesg)
	}

	verifyURL := fmt.Sprintf("/upload?name=%s&t=%s&md5=%s&cnt=1&idx=1", name, env.sid, md5Hex)
	verifyReq := httptest.NewRequest("POST", verifyURL, nil)
	verifyReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	rr2 := httptest.NewRecorder()
	serveDevice(env.h, rr2, verifyReq, env.dev)
	var vResp goup.Reply
	if err := json.Unmarshal(rr2.Body.Bytes(), &vResp); err != nil {
		t.Fatalf("decode verify: %v", err)
	}
	if vResp.Code != 200 {
		t.Fatalf("verify expected 200, got %d %s", vResp.Code, vResp.Mesg)
	}
}

func TestBuildUserMessage(t *testing.T) {
	env := setupUploadTest(t)
	body := []byte("fake-png-bytes")
	md5Hex := md5Hex(body)
	name := "photo.png"

	// 先完成一次真实上传，产生 uploads 下的文件（uploadAfterUpload 不再写 session_paths）
	env.doUpload(t, name, md5Hex, 1, 1, len(body), body, env.dev, "application/octet-stream")
	env.doVerify(t, name, md5Hex, env.dev)

	msg, err := buildUserMessage("hello", []drawerItem{{RelPath: name}}, env.uid, env.sid, "")
	if err != nil {
		t.Fatalf("buildUserMessage: %v", err)
	}
	if msg.Role != "user" {
		t.Errorf("role=%s, want user", msg.Role)
	}
	if len(msg.Content) != 2 {
		t.Fatalf("content parts=%d, want 2", len(msg.Content))
	}
	if msg.Content[0].Type != "text" || msg.Content[0].Text != "hello" {
		t.Errorf("first part=%+v", msg.Content[0])
	}
	if msg.Content[1].Type != "image_url" || !strings.HasPrefix(msg.Content[1].Image.URL, "data:image/png;base64,") {
		t.Errorf("second part=%+v", msg.Content[1])
	}
}

// ========== history.jsonl -> historyMsg 测试 ==========

func TestHistoryMsgFromInternal(t *testing.T) {
	imgURL := "data:image/png;base64,iVBORw0KGgo="

	// 用 openai.UserText + openai.UserImage 拼出 [text, image_url] 的 Message。
	// （内部 ContentPart 不可导出，只能通过 openai 暴露的构造函数构造。）
	msg := openai.UserText("看看这张图")
	msg.ID = "u-1"
	msg.UnixSecs = 12345
	imgMsg := openai.UserImage(imgURL, "")
	msg.Content = append(msg.Content, imgMsg.Content[1])

	hm := historyMsgFromInternal(msg, nil)
	if hm.Role != "user" {
		t.Errorf("role=%s, want user", hm.Role)
	}
	if hm.Content != "看看这张图" {
		t.Errorf("content=%q", hm.Content)
	}
	if len(hm.Images) != 1 || hm.Images[0] != imgURL {
		t.Errorf("images=%v, want [%s]", hm.Images, imgURL)
	}
	if hm.Time != 12345 {
		t.Errorf("time=%d, want 12345", hm.Time)
	}
}
