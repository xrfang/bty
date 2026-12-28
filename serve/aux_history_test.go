package serve

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"

	"go.xrfang.cn/agentic/tools"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// 本文件覆盖 "sidecar idx 损坏导致 history 读取 panic" 的修复：
//   - newHistorySession/Load/Range/Count 在坏 idx 上自愈（删 idx + 新 Folder 重绑）；
//   - /api/sessions/{id} 对可自愈的坏 idx 返回 200 + 完整消息；
//   - 对 jsonl 真损坏（重建 idx 也救不回）返回 500 + help，而不是 panic。

// setupHistoryTest 准备最小环境：临时 workdir + 一个用户，返回 uid 与 login。
func setupHistoryTest(t *testing.T, port int) (uint64, string) {
	t.Helper()
	tmp := t.TempDir()
	loadConfig(port, tmp)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?, ?, ?, ?)`,
		"hist", "x", 1, "Hist")
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", "hist").Uint("id")
	LoadLoginCache()
	return uid, LoginOf(uid)
}

// appendHistory 用 SDK 真实写入 n 条消息，生成一致的 history.jsonl + history.idx。
func appendHistory(t *testing.T, login, sid string, n int) {
	t.Helper()
	f, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("history.Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	for i := range n {
		m := openai.UserText(fmt.Sprintf("消息%d", i))
		m.ID = fmt.Sprintf("u%d", i)
		m.UnixSecs = int64(1700000000 + i)
		if err := f.Append(m); err != nil {
			t.Fatalf("append #%d: %v", i, err)
		}
	}
}

func idxPathOf(login, sid string) string {
	return filepath.Join(SessionDir(login, sid), "history.idx")
}

// readIdxOffsets 返回 idx 每行的 offset 字段（行数 = jsonl 非空行数）。
func readIdxOffsets(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read idx: %v", err)
	}
	var offs []string
	for ln := range strings.SplitSeq(strings.TrimRight(string(data), "\n"), "\n") {
		if ln == "" {
			continue
		}
		offs = append(offs, strings.SplitN(ln, ",", 2)[0])
	}
	return offs
}

// corruptIdx 保持 idx 行数不变，把每条记录的偏移"整体后移一条"（首条保持不变，
// 后续指向原第 i+1 条的起始位置，越界取末条）。于是首条切片 [o0, o2) 正好跨过
// 两条完整消息 —— 精确复现日志里的 "invalid character '{' after top-level value"
// （行数不变，SDK 的 validateIdx 察觉不到）。
func corruptIdx(t *testing.T, login, sid string) {
	t.Helper()
	p := idxPathOf(login, sid)
	offs := readIdxOffsets(t, p)
	if len(offs) < 3 {
		t.Fatalf("corruptIdx 需要 >=3 条消息，got %d", len(offs))
	}
	var sb strings.Builder
	for i := range offs {
		j := i
		if i > 0 {
			j = i + 1
			if j >= len(offs) {
				j = len(offs) - 1
			}
		}
		fmt.Fprintf(&sb, "%s,user\n", offs[j])
	}
	if err := os.WriteFile(p, []byte(sb.String()), 0644); err != nil {
		t.Fatalf("write corrupt idx: %v", err)
	}
}

// TestHistorySessionHealsCorruptIdx：坏 idx（行数一致、偏移错位）下，裸 SDK 读失败，
// 自愈封装读成功，且 idx 被重建为与原始一致的正确偏移。
func TestHistorySessionHealsCorruptIdx(t *testing.T) {
	uid, login := setupHistoryTest(t, 18910)
	const sid = "0190d5d0-1234-7000-8000-000hist0corr01"
	appendHistory(t, login, sid, 3)
	wantOffs := readIdxOffsets(t, idxPathOf(login, sid))
	corruptIdx(t, login, sid)
	corrupted := readIdxOffsets(t, idxPathOf(login, sid))
	if reflect.DeepEqual(corrupted, wantOffs) {
		t.Fatal("corruptIdx 未真正改变偏移，用例前提不成立")
	}

	// 前提成立性检查：裸 SDK 确实读不出来（error 而非 panic）
	raw, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("history.Folder: %v", err)
	}
	if err := raw.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	_, rawErr := raw.Load()
	if rawErr == nil {
		t.Fatal("裸 SDK 读取坏 idx 竟成功，用例前提不成立")
	}
	if !strings.Contains(rawErr.Error(), "invalid character") {
		t.Fatalf("裸 SDK 报错与日志症状不符: %v", rawErr)
	}
	t.Logf("✓ 坏 idx 复现日志症状: %v", rawErr)

	// 自愈读取
	hs, err := newHistorySession(uid, sid)
	if err != nil {
		t.Fatalf("newHistorySession: %v", err)
	}
	msgs, err := hs.Load()
	if err != nil {
		t.Fatalf("自愈后 Load 仍失败: %v", err)
	}
	// Bind 时 SetMeta 会追加一条 role=meta 的版本戳消息，过滤后再断言业务消息。
	var biz []openai.Message
	for _, m := range msgs {
		if m.Role != "meta" {
			biz = append(biz, m)
		}
	}
	if len(biz) != 3 {
		t.Fatalf("自愈后业务消息数=%d, want 3", len(biz))
	}
	if biz[0].Role != "user" {
		t.Errorf("首条 role=%q, want user", biz[0].Role)
	}
	// idx 应已重建为正确偏移，且末尾多一条 bind 时追加的 meta 版本戳
	gotOffs := readIdxOffsets(t, idxPathOf(login, sid))
	if len(gotOffs) != len(wantOffs)+1 || !reflect.DeepEqual(gotOffs[:len(wantOffs)], wantOffs) {
		t.Fatalf("idx 未正确重建: got %v, want %v + 1 条 meta", gotOffs, wantOffs)
	}
	t.Logf("✓ 自愈成功：读到 3 条业务消息，idx 已重建 offsets=%v", gotOffs)
}

// TestNewBoundHistoryHealsCorruptIdx：runChat 经 newBoundHistory 拿到的实例在坏 idx 下
// 也能自愈（Emit 内部 Load 走同一实例），读到 3 条业务消息且 idx 偏移重建。
func TestNewBoundHistoryHealsCorruptIdx(t *testing.T) {
	uid, login := setupHistoryTest(t, 18915)
	const sid = "0190d5d0-1234-7000-8000-000hist0nbh001"
	appendHistory(t, login, sid, 3)
	wantOffs := readIdxOffsets(t, idxPathOf(login, sid))
	corruptIdx(t, login, sid)

	// 前提成立性检查：裸 SDK 确实读不出来（error 而非 panic）
	raw, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("history.Folder: %v", err)
	}
	if err := raw.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, rawErr := raw.Load(); rawErr == nil || !strings.Contains(rawErr.Error(), "invalid character") {
		t.Fatalf("裸 SDK 报错与日志症状不符: %v", rawErr)
	}

	hs, err := newBoundHistory(uid, sid)
	if err != nil {
		t.Fatalf("newBoundHistory: %v", err)
	}
	msgs, err := hs.Load()
	if err != nil {
		t.Fatalf("自愈后 Load 仍失败: %v", err)
	}
	// Bind 时 SetMeta 会追加一条 role=meta 的版本戳消息，过滤后再断言业务消息。
	var biz []openai.Message
	for _, m := range msgs {
		if m.Role != "meta" {
			biz = append(biz, m)
		}
	}
	if len(biz) != 3 {
		t.Fatalf("自愈后业务消息数=%d, want 3", len(biz))
	}
	gotOffs := readIdxOffsets(t, idxPathOf(login, sid))
	if len(gotOffs) != len(wantOffs)+1 || !reflect.DeepEqual(gotOffs[:len(wantOffs)], wantOffs) {
		t.Fatalf("idx 未正确重建: got %v, want %v + 1 条 meta", gotOffs, wantOffs)
	}
	t.Logf("✓ newBoundHistory 坏 idx 自愈：读到 3 条业务消息，idx 已重建 offsets=%v", gotOffs)
}

// TestHistorySessionHealsGarbageIdx：idx 内容非法（SDK 的 Bind 自身就报错）时也能自愈。
func TestHistorySessionHealsGarbageIdx(t *testing.T) {
	uid, login := setupHistoryTest(t, 18911)
	const sid = "0190d5d0-1234-7000-8000-000hist0garb01"
	appendHistory(t, login, sid, 2)
	if err := os.WriteFile(idxPathOf(login, sid), []byte("abc,user\n"), 0644); err != nil {
		t.Fatal(err)
	}

	hs, err := newHistorySession(uid, sid)
	if err != nil {
		t.Fatalf("Bind 自愈失败: %v", err)
	}
	msgs, err := hs.Load()
	if err != nil {
		t.Fatalf("Load 失败: %v", err)
	}
	// Bind 时追加的 meta 版本戳不计入业务消息
	var biz []openai.Message
	for _, m := range msgs {
		if m.Role != "meta" {
			biz = append(biz, m)
		}
	}
	if len(biz) != 2 {
		t.Fatalf("业务消息数=%d, want 2", len(biz))
	}
	t.Log("✓ 非法 idx 内容（Bind 即失败）也能自愈")
}

// TestHandleGetSessionSelfHealsCorruptIdx：走真实 HTTP 链路，坏 idx 不再 500/panic，
// 而是自愈后返回完整消息。
func TestHandleGetSessionSelfHealsCorruptIdx(t *testing.T) {
	uid, login := setupHistoryTest(t, 18912)
	register()
	const sid = "0190d5d0-1234-7000-8000-000hist0http01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "自愈")
	appendHistory(t, login, sid, 3)
	corruptIdx(t, login, sid)

	rr := getSession(t, sid, bindTestDevice(t, uid))
	if rr.Code != http.StatusOK {
		t.Fatalf("GET 状态码=%d, body=%s", rr.Code, rr.Body.String())
	}
	var resp struct {
		Data struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, rr.Body.String())
	}
	if len(resp.Data.Messages) != 3 {
		t.Fatalf("消息数=%d, want 3 (body=%s)", len(resp.Data.Messages), rr.Body.String())
	}
	if resp.Data.Messages[0].Content != "消息0" {
		t.Errorf("首条 content=%q, want 消息0", resp.Data.Messages[0].Content)
	}
	t.Log("✓ /api/sessions/{id} 对坏 idx 自愈并返回 200 + 3 条消息")
}

// TestHandleGetSessionBrokenJSONLReturns500：jsonl 本身真损坏（重建 idx 也救不回）时，
// 返回 500 + help 文案，且不 panic。
func TestHandleGetSessionBrokenJSONLReturns500(t *testing.T) {
	uid, login := setupHistoryTest(t, 18913)
	register()
	const sid = "0190d5d0-1234-7000-8000-000hist0brok01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "损坏")

	// jsonl：1 条正常 + 1 条非法 JSON；idx 行数与 jsonl 一致，避免 validateIdx 重建
	dir := SessionDir(login, sid)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(openai.UserText("正常一条"))
	jsonl := append(append([]byte{}, b...), '\n')
	jsonl = append(jsonl, []byte("not-json\n")...)
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), jsonl, 0644); err != nil {
		t.Fatal(err)
	}
	idx := fmt.Sprintf("0,user\n%d,user\n", len(b)+1)
	if err := os.WriteFile(idxPathOf(login, sid), []byte(idx), 0644); err != nil {
		t.Fatal(err)
	}

	rr := getSession(t, sid, bindTestDevice(t, uid))
	// hap API 风格回复：HTTP 恒 200，业务码在 body.code
	var resp struct {
		Code int    `json:"code"`
		Mesg string `json:"mesg"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v (body=%s)", err, rr.Body.String())
	}
	if resp.Code != http.StatusInternalServerError {
		t.Fatalf("业务码=%d, want 500 (body=%s)", resp.Code, rr.Body.String())
	}
	if !strings.Contains(resp.Mesg, "读取会话历史失败") {
		t.Errorf("mesg=%q, 期望含 读取会话历史失败", resp.Mesg)
	}
	t.Logf("✓ jsonl 真损坏 → 500 + help（无 panic）: %s", resp.Mesg)
}

// TestHistorySessionRehealBrokenJSONLStillFails：jsonl 本身非法（重建 idx 也救不回）时，
// 自愈不掩盖真损坏：newHistorySession 自愈一次后仍失败，reheal 也如实报错，不无限重试。
func TestHistorySessionRehealBrokenJSONLStillFails(t *testing.T) {
	uid, login := setupHistoryTest(t, 18914)
	const sid = "0190d5d0-1234-7000-8000-000hist0rehl01"
	dir := SessionDir(login, sid)
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	// 与 TestHandleGetSessionBrokenJSONLReturns500 同构：1 条正常 + 1 条非法 JSON，
	// idx 行数与 jsonl 一致，Bind 放行后 syncMeta 读 jsonl 才失败。
	b, _ := json.Marshal(openai.UserText("正常一条"))
	jsonl := append(append([]byte{}, b...), '\n')
	jsonl = append(jsonl, []byte("not-json\n")...)
	if err := os.WriteFile(filepath.Join(dir, "history.jsonl"), jsonl, 0644); err != nil {
		t.Fatal(err)
	}
	idx := fmt.Sprintf("0,user\n%d,user\n", len(b)+1)
	if err := os.WriteFile(idxPathOf(login, sid), []byte(idx), 0644); err != nil {
		t.Fatal(err)
	}

	if _, err := newHistorySession(uid, sid); err == nil {
		t.Fatal("jsonl 真损坏时 newHistorySession 竟成功")
	}
	// reheal 删 idx 重建后仍应报错，而不是返回 nil 让调用方误以为已修好
	hs := &historySession{uid: uid, sid: sid}
	if err := hs.reheal(); err == nil {
		t.Fatal("jsonl 真损坏时 reheal 竟成功，掩盖了真损坏")
	}
	// 自愈只执行一次：healed 已置位，再次 rebind 被拒绝
	if err := hs.rebind(); err == nil {
		t.Fatal("reheal 后 rebind 未被拒绝，可能无限重试")
	}
	t.Log("✓ jsonl 真损坏：自愈一次后如实报错，不无限重试")
}

// getSession 走 http.DefaultServeMux 的真实路由 GET /api/sessions/{id}。
func getSession(t *testing.T, sid, dev string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("GET", "/api/sessions/"+sid, nil)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	return rr
}

// readMetaAttrs 读取 history.jsonl 中所有 role=meta/origin=meta-attrs 的属性，后者覆盖前者。
func readMetaAttrs(t *testing.T, login, sid string) map[string]string {
	t.Helper()
	f, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("history.Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	msgs, err := f.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	attrs := map[string]string{}
	for _, m := range msgs {
		if m.Role != "meta" || m.Origin != "meta-attrs" {
			continue
		}
		for _, p := range m.Content {
			if p.Text == "" {
				delete(attrs, p.Type)
			} else {
				attrs[p.Type] = p.Text
			}
		}
	}
	return attrs
}

// TestSetSessionMeta 验证 name/proj 以 meta 属性内嵌 jsonl：name=用户名（非 id）、
// proj=is_home=1 的 path；不记 created/updated；同值重复调用不追加新 meta 消息。
func TestSetSessionMeta(t *testing.T) {
	uid, login := setupHistoryTest(t, 18920)
	const sid = "0190d5d0-1234-7000-8000-000setsmeta01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "meta")
	const home = "/home/xrfang/proj-demo"
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home)

	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta: %v", err)
	}
	attrs := readMetaAttrs(t, login, sid)
	if attrs["name"] != login {
		t.Errorf("name=%q, want 用户名 %q（非 user_id）", attrs["name"], login)
	}
	if attrs["proj"] != home {
		t.Errorf("proj=%q, want %q", attrs["proj"], home)
	}
	if _, ok := attrs["created"]; ok {
		t.Error("不应记 created")
	}
	if _, ok := attrs["updated"]; ok {
		t.Error("不应记 updated")
	}
	if _, ok := attrs["user_id"]; ok {
		t.Error("不应记 user_id")
	}
	t.Logf("✓ meta 内嵌 jsonl: name=%q proj=%q", attrs["name"], attrs["proj"])

	// 同值重复调用：不追加新 meta 消息（SetMeta 同值不写）。
	before := len(readIdxOffsets(t, idxPathOf(login, sid)))
	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta 第二次: %v", err)
	}
	after := len(readIdxOffsets(t, idxPathOf(login, sid)))
	if after != before {
		t.Errorf("同值重复调用追加了 meta 消息: idx 行数 %d→%d", before, after)
	}
	t.Logf("✓ 同值重复调用不追加（idx 行数保持 %d）", after)
}

// TestSetSessionMetaProjChange 验证 proj 变化后追加一条新 meta 记录，恢复时可读到最新值。
func TestSetSessionMetaProjChange(t *testing.T) {
	uid, login := setupHistoryTest(t, 18921)
	const sid = "0190d5d0-1234-7000-8000-000setsmeta02"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "meta")
	const home1 = "/home/xrfang/proj-a"
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home1)

	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta: %v", err)
	}
	// 切换 project home：清旧 is_home，置新。
	const home2 = "/home/xrfang/proj-b"
	dbop.Exec(cf.DB(), `UPDATE session_paths SET is_home=0 WHERE session_id=?`, sid)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home2)

	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta 切换后: %v", err)
	}
	attrs := readMetaAttrs(t, login, sid)
	if attrs["proj"] != home2 {
		t.Errorf("切换后 proj=%q, want %q", attrs["proj"], home2)
	}
	// 两条 meta 属性消息：首条 proj-a，次条 proj-b。
	f, _ := history.Folder(workDir)
	_ = f.Bind("users", login, sid, "history")
	msgs, _ := f.Load()
	var attrMsgs int
	for _, m := range msgs {
		if m.Role == "meta" && m.Origin == "meta-attrs" {
			attrMsgs++
		}
	}
	if attrMsgs != 2 {
		t.Errorf("proj 切换应追加 2 条 meta 属性消息, got %d", attrMsgs)
	}
	t.Logf("✓ proj 切换追加新记录，恢复读到最新值 %q（共 %d 条 meta）", attrs["proj"], attrMsgs)
}

// countMetaAttrs 统计 history.jsonl 中 role=meta/origin=meta-attrs 的属性消息条数。
func countMetaAttrs(t *testing.T, login, sid string) int {
	t.Helper()
	f, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("history.Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	msgs, err := f.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	n := 0
	for _, m := range msgs {
		if m.Role == "meta" && m.Origin == "meta-attrs" {
			n++
		}
	}
	return n
}

// TestHandleAddPathRefreshesProjMeta 走真实 handleAddPath 写入点：切换 project home
// 后 jsonl 追加一条新的 meta 记录，恢复读到最新 proj。覆盖"切换工作目录后 jsonl
// 出现新的 meta 记录"这一验收点。
func TestHandleAddPathRefreshesProjMeta(t *testing.T) {
	uid, login := setupHistoryTest(t, 18922)
	const sid = "0190d5d0-1234-7000-8000-000addpmeta01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "paths")

	// 首个 home（temp 目录下的真实子目录，避免 git 根升级与禁止目录判定）
	home1 := filepath.Join(t.TempDir(), "proj-a")
	if err := os.MkdirAll(home1, 0755); err != nil {
		t.Fatal(err)
	}
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home1)
	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta 初始: %v", err)
	}
	before := countMetaAttrs(t, login, sid)
	if attrs := readMetaAttrs(t, login, sid); attrs["proj"] != home1 {
		t.Fatalf("初始 proj=%q, want %q", attrs["proj"], home1)
	}

	// 切换到新 home（home=1 换绑）
	home2 := filepath.Join(t.TempDir(), "proj-b")
	if err := os.MkdirAll(home2, 0755); err != nil {
		t.Fatal(err)
	}
	a := arg.Acquire()
	defer a.Release()
	a.WithContext("uid", uid)
	a.Set("sid", sid)
	a.Set("path", home2)
	a.Set("home", true)
	res := handleAddPath(a, nil, httptest.NewRequest("POST", "/api/paths/"+sid, nil))
	rep, ok := res.(hap.ReplySpec)
	if !ok || rep.Code != http.StatusOK {
		t.Fatalf("handleAddPath 返回=%v", res)
	}

	after := countMetaAttrs(t, login, sid)
	if after != before+1 {
		t.Fatalf("切换 home 后 meta 记录数 %d→%d, want +1", before, after)
	}
	if attrs := readMetaAttrs(t, login, sid); attrs["proj"] != home2 {
		t.Fatalf("切换后 proj=%q, want %q", attrs["proj"], home2)
	}
	t.Logf("✓ handleAddPath 切换 home 追加 meta 记录，proj=%q（%d→%d）", home2, before, after)
}

// TestEnsureImplicitHomeRefreshesProjMeta 验证"空窗期首条消息"派生隐式 workdir 这一
// 写入点：无 home 行时 ensureImplicitHome 落库后 jsonl 出现 proj=workdir 的 meta 记录。
func TestEnsureImplicitHomeRefreshesProjMeta(t *testing.T) {
	uid, login := setupHistoryTest(t, 18923)
	const sid = "0190d5d0-1234-7000-8000-000implmeta01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "implicit")

	// 空窗期：session_paths 零行
	workdir := ensureImplicitHome(uid, sid)
	attrs := readMetaAttrs(t, login, sid)
	if attrs["proj"] != workdir {
		t.Fatalf("proj=%q, want 隐式 workdir %q", attrs["proj"], workdir)
	}
	if attrs["name"] != login {
		t.Fatalf("name=%q, want %q", attrs["name"], login)
	}
	if n := countMetaAttrs(t, login, sid); n != 1 {
		t.Fatalf("应追加 1 条 meta 记录, got %d", n)
	}
	t.Logf("✓ 隐式 workdir 派生追加 meta 记录，proj=%q", workdir)
}

// TestSwitchSessionHomeRefreshesProjMeta 验证 task 隐式自动切换 home 的写入点：
// switchSessionHome 永久换绑后 jsonl 追加一条 proj=新 home 的 meta 记录。
func TestSwitchSessionHomeRefreshesProjMeta(t *testing.T) {
	uid, login := setupHistoryTest(t, 18924)
	const sid = "0190d5d0-1234-7000-8000-000swhomemeta01"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "switch")

	home1 := filepath.Join(t.TempDir(), "old-proj")
	os.MkdirAll(home1, 0755)
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home1)
	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta 初始: %v", err)
	}
	before := countMetaAttrs(t, login, sid)

	home2 := filepath.Join(t.TempDir(), "new-proj")
	if err := switchSessionHome(login, sid, home2, tools.NewGuard()); err != nil {
		t.Fatalf("switchSessionHome: %v", err)
	}
	after := countMetaAttrs(t, login, sid)
	if after != before+1 {
		t.Fatalf("switchSessionHome 后 meta 记录数 %d→%d, want +1", before, after)
	}
	if attrs := readMetaAttrs(t, login, sid); attrs["proj"] != home2 {
		t.Fatalf("切换后 proj=%q, want %q", attrs["proj"], home2)
	}
	t.Logf("✓ switchSessionHome 切换 home 追加 meta 记录，proj=%q（%d→%d）", home2, before, after)
}

// jsonlLineOffsets 返回 jsonl 每行行首的字节偏移（十进制字符串），与 idx 的 offset 同口径。
func jsonlLineOffsets(t *testing.T, path string) []string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	s := string(data)
	var offs []string
	for pos := 0; pos < len(s); {
		offs = append(offs, strconv.Itoa(pos))
		nl := strings.IndexByte(s[pos:], '\n')
		if nl < 0 {
			break
		}
		pos += nl + 1
	}
	return offs
}

// TestConcurrentAppendKeepsIdxConsistent：两个独立 historySession 实例对同一会话并发追加，
// 会话写锁应保证 jsonl 与 idx 的偏移始终一致，且读回无错。多轮重复以提高竞争命中率。
func TestConcurrentAppendKeepsIdxConsistent(t *testing.T) {
	uid, login := setupHistoryTest(t, 18916)
	const rounds = 5
	const perG = 10
	for r := range rounds {
		sid := fmt.Sprintf("0190d5d0-1234-7000-8000-000hist0conc%02d", r)
		h1, err := newHistorySession(uid, sid)
		if err != nil {
			t.Fatalf("round %d newHistorySession #1: %v", r, err)
		}
		h2, err := newHistorySession(uid, sid)
		if err != nil {
			t.Fatalf("round %d newHistorySession #2: %v", r, err)
		}

		var wg sync.WaitGroup
		start := make(chan struct{})
		errs := make(chan error, 2)
		appendFn := func(h *historySession, tag string) {
			defer wg.Done()
			<-start
			for i := range perG {
				m := openai.UserText(fmt.Sprintf("r%d-%s-%d", r, tag, i))
				m.ID = fmt.Sprintf("r%d-%s-%d", r, tag, i)
				m.UnixSecs = int64(1700000000 + i)
				if err := h.Append(m); err != nil {
					errs <- err
					return
				}
			}
		}
		wg.Add(2)
		go appendFn(h1, "a")
		go appendFn(h2, "b")
		close(start)
		wg.Wait()
		close(errs)
		for err := range errs {
			t.Fatalf("round %d 并发 Append 失败: %v", r, err)
		}

		// idx 偏移必须与 jsonl 各行行首字节偏移逐条一致
		want := jsonlLineOffsets(t, filepath.Join(SessionDir(login, sid), "history.jsonl"))
		got := readIdxOffsets(t, idxPathOf(login, sid))
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("round %d idx 偏移错位:\n got=%v\nwant=%v", r, got, want)
		}

		msgs, err := h1.Load()
		if err != nil {
			t.Fatalf("round %d Load 失败: %v", r, err)
		}
		var biz int
		for _, m := range msgs {
			if m.Role != "meta" {
				biz++
			}
		}
		if biz != 2*perG {
			t.Fatalf("round %d 业务消息数=%d, want %d", r, biz, 2*perG)
		}
	}
	t.Logf("✓ %d 轮双实例并发追加：idx 偏移与 jsonl 行首偏移逐条一致，Load 无错", rounds)
}
