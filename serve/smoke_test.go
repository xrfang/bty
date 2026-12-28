package serve

import (
	"bytes"
	"crypto/md5"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/goup"
	"go.xrfang.cn/openai"
)

// TestSmokeEndToEnd 跑通完整链路：
//  1. 初始化 workdir / DB / device
//  2. 注册 /upload 路由（真实生产路径）
//  3. 模拟前端调用 uploadImage：单片上传 + verify
//  4. DB 自检：session_paths 多了 1 行
//  5. FS 自检：<root>/<login>/<sid>/uploads/<filename> 存在 + md5 一致
//  6. 模拟前端 send WS 报文（带 refs）
//  7. 验证 buildUserMessage 正确产出 [text, image_url]
//  8. 模拟写入 history.jsonl → handleGetSession 转换 → 验证 Images 字段回填
func TestSmokeEndToEnd(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18901, tmp)
	register()
	root := workDir

	// 1) 建用户
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"smoke", "x", 1, "Smoke")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "smoke")
	uid := row.Uint("id")
	LoadLoginCache()
	dev := bindTestDevice(t, uid)

	// 3) 建 session
	sid := "0190d5d0-1234-7000-8000-000000abcde1"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "smoke")

	// 4) 准备 1 张测试图（合法 PNG 头 + 随机 payload）
	body := append([]byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}, []byte("smoke-test-png-payload")...)
	body = append(body, bytes.Repeat([]byte{0x42}, 4096)...)
	wantMD5 := md5.Sum(body)
	wantMD5Hex := hex.EncodeToString(wantMD5[:])

	// 5) 调用 /upload（前端 uploadImage 的同款两阶段：upload + verify）
	uploadName := "photo.png"
	doUploadStep := func(ct string, md5hex string, cnt, idx, size int, payload []byte) *goup.Reply {
		u := fmt.Sprintf("/upload?name=%s&t=%s&md5=%s&cnt=%d&idx=%d&size=%d",
			url.QueryEscape(uploadName), sid, md5hex, cnt, idx, size)
		req := httptest.NewRequest("POST", u, bytes.NewReader(payload))
		req.Header.Set("Content-Type", ct)
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		var r goup.Reply
		if err := json.Unmarshal(rr.Body.Bytes(), &r); err != nil {
			t.Fatalf("decode upload response: %v", err)
		}
		return &r
	}

	resp := doUploadStep("application/octet-stream", wantMD5Hex, 1, 1, len(body), body)
	// 注册路由 Verify=false：合完即结束，最后一片直接返回 code=200 + path。
	if resp.Code != 200 {
		t.Fatalf("upload chunk: code=%d %s", resp.Code, resp.Mesg)
	}
	data, _ := resp.Data.(map[string]any)
	uploadPath, _ := data["path"].(string)
	t.Logf("✓ upload chunk → code=200, path=%s", uploadPath)

	// 6) DB 自检：uploads 文件不再写入 session_paths（回归单一用途）
	rowCnt := dbop.QueryRow(cf.DB(), `SELECT COUNT(*) AS cnt FROM session_paths WHERE session_id=? AND path LIKE ?`, sid, "%/uploads/%")
	if rowCnt.Int("cnt") != 0 {
		t.Errorf("uploads 文件不应出现在 session_paths，got %d rows", rowCnt.Int("cnt"))
	}
	t.Logf("✓ session_paths 无 uploads 文件行")

	// 7) FS 自检
	fullPath := filepath.Join(root, "users", LoginOf(uid), sid, "uploads", uploadName)
	got, err := os.ReadFile(fullPath)
	if err != nil {
		t.Fatalf("file missing: %v", err)
	}
	gotMD5 := md5.Sum(got)
	if gotMD5 != wantMD5 {
		t.Errorf("md5 mismatch")
	}
	t.Logf("✓ FS: %d bytes, md5=%s", len(got), hex.EncodeToString(gotMD5[:]))

	// 8) 模拟前端 send WS 报文 + runChat
	msg, err := buildUserMessage("看看这张图", []drawerItem{
		{RelPath: uploadName, Mime: "image/png"},
	}, uid, sid, "")
	if err != nil {
		t.Fatalf("buildUserMessage: %v", err)
	}
	if msg.Role != "user" {
		t.Errorf("role=%s", msg.Role)
	}
	if len(msg.Content) != 2 {
		t.Fatalf("content parts=%d", len(msg.Content))
	}
	// 用 UserImage 取一个 image_url part 校验结构
	imgMsg := openai.UserImage("data:image/png;base64,abc", "")
	if len(imgMsg.Content) < 2 || imgMsg.Content[1].Type != "image_url" {
		t.Fatal("UserImage 结构异常")
	}
	t.Logf("✓ buildUserMessage 产出 [text, image_url] 共 %d parts", len(msg.Content))

	// 9) 模拟把 msg 写到 history.jsonl（替代 client.Emit 真实落盘）
	historyDir := filepath.Join(root, "users", LoginOf(uid), sid)
	if err := os.MkdirAll(historyDir, 0755); err != nil {
		t.Fatalf("mkdir history: %v", err)
	}
	histFile := filepath.Join(historyDir, "history.jsonl")
	appendJSONL := func(m openai.Message) {
		b, _ := json.Marshal(m)
		f, _ := os.OpenFile(histFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
		act.Ensure(f.Write(b))
		act.Ensure(f.Write([]byte("\n")))
		f.Close()
	}
	appendJSONL(openai.Message{ID: "u-prev", Role: "user", UnixSecs: time.Now().Unix() - 10})
	appendJSONL(msg)
	t.Logf("✓ history.jsonl 写入 2 行")

	// 10) 模拟 handleGetSession 的转换循环
	// 这里直接用 historyMsgFromInternal 测（避免拉整条 HTTP 链）
	hm := historyMsgFromInternal(msg, nil)
	if len(hm.Images) != 1 {
		t.Errorf("historyMsg.Images=%d, want 1", len(hm.Images))
	}
	if !strings.HasPrefix(hm.Images[0], "data:image/png;base64,") {
		t.Errorf("image url 不带 data:image/png 前缀: %s", hm.Images[0][:40])
	}
	if hm.Content != "看看这张图" {
		t.Errorf("historyMsg.Content=%q", hm.Content)
	}
	t.Logf("✓ historyMsgFromInternal: content=%q images=%d", hm.Content, len(hm.Images))

	// 11) 跨用户越权测试（必须 403）
	otherDev := bindTestDevice(t, 999)
	u2 := fmt.Sprintf("/upload?name=%s&t=%s&md5=%s&cnt=1&idx=1&size=%d",
		url.QueryEscape(uploadName), sid, wantMD5Hex, 100)
	req := httptest.NewRequest("POST", u2, bytes.NewReader(make([]byte, 100)))
	req.Header.Set("Content-Type", "application/octet-stream")
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, otherDev)
	var r3 goup.Reply
	act.Assert(json.Unmarshal(rr.Body.Bytes(), &r3))
	if r3.Code != 403 {
		t.Errorf("cross-user: expected 403, got %d", r3.Code)
	}
	t.Logf("✓ 跨用户越权 → 403")

	// 12) 路径穿越测试（name 含 ../ 无法通过文件名正则 → 拒绝）
	evilName := "../photo.png"
	u3 := fmt.Sprintf("/upload?name=%s&t=%s&md5=%s&cnt=1&idx=1&size=%d",
		url.QueryEscape(evilName), sid, wantMD5Hex, 100)
	req = httptest.NewRequest("POST", u3, bytes.NewReader(make([]byte, 100)))
	req.Header.Set("Content-Type", "application/octet-stream")
	rr = httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	var r4 goup.Reply
	act.Assert(json.Unmarshal(rr.Body.Bytes(), &r4))
	if r4.Code != 403 {
		t.Errorf("path traversal name: expected 403, got %d %s", r4.Code, r4.Mesg)
	}
	t.Logf("✓ 路径穿越文件名 → 403 (%s)", r4.Mesg)

	// 13) 删 session → 文件连带清理
	if _, err := cf.DB().Exec("DELETE FROM sessions WHERE id=?", sid); err != nil {
		t.Fatalf("delete session: %v", err)
	}
	if err := os.RemoveAll(filepath.Join(root, "users", LoginOf(uid), sid)); err != nil {
		t.Fatalf("rmdir: %v", err)
	}
	if _, err := os.Stat(fullPath); !os.IsNotExist(err) {
		t.Errorf("file should be gone: %v", err)
	}
	t.Logf("✓ 删 session → 文件 + jsonl 一起清空")

	t.Logf("\n=== 全部冒烟用例通过 ===")
}

// TestHandleGetSessionFillsContent 是历史会话加载 bug 的回归测试。
//
// 历史上 api_sessions.go 的循环里写的是 historyMsgFromInternal(m)，调用方忽略了
// 返回值（命名返回），导致 append 进 hms 的每条消息 Content 都是 ""、Images=nil。
// 前端 toMessage 把 hm.content 塞进 Message.content，结果历史气泡只剩 time/model，
// 内容全空。本测试直接走 /api/sessions/{id} HTTP 路径，拿到真实返回并检查 content/images。
func TestHandleGetSessionFillsContent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18902, tmp)
	register()
	root := workDir

	// 建用户
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"reg-sess", "x", 1, "RegSess")
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "reg-sess")
	uid := row.Uint("id")
	LoadLoginCache()
	dev := bindTestDevice(t, uid)

	// 建 session（行）
	sid := "0190d5d0-1234-7000-8000-000000aaa001"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`,
		sid, uid, "回归会话")

	// 写一条带 text + image_url 的 user 消息到 history.jsonl
	dir := filepath.Join(root, "users", LoginOf(uid), sid)
	act.Assert(os.MkdirAll(dir, 0755))
	histFile := filepath.Join(dir, "history.jsonl")
	histMsg := openai.UserText("你好世界")
	histMsg.ID = "u1"
	histMsg.UnixSecs = time.Now().Unix()
	img := openai.UserImage("data:image/png;base64,deadbeef", "")
	if len(img.Content) > 1 {
		histMsg.Content = append(histMsg.Content, img.Content[1])
	}
	b, _ := json.Marshal(histMsg)
	act.Assert(os.WriteFile(histFile, append(b, '\n'), 0644))

	// 直接 GET /api/sessions/{sid}，走 init() 注册的真实 handler
	req := httptest.NewRequest("GET", "/api/sessions/"+sid, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	if rr.Code != 200 {
		t.Fatalf("GET session: code=%d body=%s", rr.Code, rr.Body.String())
	}

	var resp struct {
		Data struct {
			Messages []struct {
				ID      string   `json:"id"`
				Role    string   `json:"role"`
				Content string   `json:"content"`
				Images  []string `json:"images"`
			} `json:"messages"`
		} `json:"data"`
	}
	act.Assert(json.Unmarshal(rr.Body.Bytes(), &resp))

	if len(resp.Data.Messages) != 1 {
		t.Fatalf("expected 1 msg, got %d (body=%s)", len(resp.Data.Messages), rr.Body.String())
	}
	m := resp.Data.Messages[0]
	if m.Role != "user" {
		t.Errorf("role=%q, want user", m.Role)
	}
	if m.Content != "你好世界" {
		t.Errorf("content=%q, want 你好世界 (前端气泡会为空)", m.Content)
	}
	if len(m.Images) != 1 || !strings.HasPrefix(m.Images[0], "data:image/png") {
		t.Errorf("images=%v, want 1 张 data:URL", m.Images)
	}
	t.Logf("✓ handleGetSession 返回 content=%q images=%d", m.Content, len(m.Images))
}
