package serve

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"io"
	"os"
	"path/filepath"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/history"
)

// TestMetaSurvivesArchivePackRestore 端到端验证 name/proj meta 随归档/打包走、恢复可读。
// sandbox 跨设备 rename 有 EXDEV 限制，故用字节拷贝模拟归档 rename（rename 不改文件内容），
// 再走真实 packDateDir 打包与 history.Folder 恢复读取。
func TestMetaSurvivesArchivePackRestore(t *testing.T) {
	uid, login := setupHistoryTest(t, 18930)
	const sid = "0190d5d0-1234-7000-8000-000archive01"
	const home = "/home/xrfang/proj-archive"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "archive")
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home)

	// 写入 name/proj meta，再追加一条普通 user 消息。
	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta: %v", err)
	}
	f, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := f.Append(openai.UserText("归档前的问题")); err != nil {
		t.Fatalf("append: %v", err)
	}
	if attrs := readMetaAttrs(t, login, sid); attrs["name"] != login || attrs["proj"] != home {
		t.Fatalf("归档前 meta 不符: %+v", attrs)
	}

	// 1) 读 jsonl 原始字节，确认 meta 消息 role=meta + Origin=meta-attrs（过滤依据）。
	jsonl, err := os.ReadFile(SessionPath(login, sid))
	if err != nil {
		t.Fatalf("read jsonl: %v", err)
	}
	if !contains(jsonl, `"role":"meta"`) || !contains(jsonl, `"origin":"meta-attrs"`) {
		t.Fatalf("jsonl 未含 role=meta/origin=meta-attrs 消息: %s", jsonl)
	}

	// 2) 模拟归档 rename：把整个 session 目录字节搬到 archive/<login>/<date>/ 下。
	const date = "2024-05-10"
	archDir := filepath.Join(dataDir(login, nil), date, sid)
	if err := os.MkdirAll(archDir, 0755); err != nil {
		t.Fatalf("mkdir archive: %v", err)
	}
	if err := os.WriteFile(filepath.Join(archDir, "history.jsonl"), jsonl, 0644); err != nil {
		t.Fatalf("write archived jsonl: %v", err)
	}

	// 3) 真实打包：packDateDir 生成 <date>.tar.gz 并删除源目录。
	packDateDir(login, date)
	gzPath := filepath.Join(dataDir(login, nil), date+".tar.gz")
	if _, err := os.Stat(gzPath); err != nil {
		t.Fatalf("tar.gz 未生成: %v", err)
	}
	if _, err := os.Stat(archDir); !os.IsNotExist(err) {
		t.Fatalf("归档源目录未删除: %v", err)
	}

	// 4) 从 tar.gz 解出 history.jsonl，字节须与归档前一致（meta 随文件走）。
	packed := readTarFile(t, gzPath, filepath.ToSlash(filepath.Join(date, sid, "history.jsonl")))
	if string(packed) != string(jsonl) {
		t.Fatalf("打包后 jsonl 字节变化: got %d bytes, want %d", len(packed), len(jsonl))
	}

	// 5) 模拟恢复：把解出的 jsonl 放到新 session 目录，Load() 读出 name/proj。
	const restoredSid = "0190d5d0-1234-7000-8000-000restored1"
	restoredDir := SessionDir(login, restoredSid)
	if err := os.MkdirAll(restoredDir, 0755); err != nil {
		t.Fatalf("mkdir restored: %v", err)
	}
	if err := os.WriteFile(filepath.Join(restoredDir, "history.jsonl"), packed, 0644); err != nil {
		t.Fatalf("write restored jsonl: %v", err)
	}
	rf, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("Folder restored: %v", err)
	}
	if err := rf.Bind("users", login, restoredSid, "history"); err != nil {
		t.Fatalf("bind restored: %v", err)
	}
	msgs, err := rf.Load()
	if err != nil {
		t.Fatalf("load restored: %v", err)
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
	if attrs["name"] != login || attrs["proj"] != home {
		t.Fatalf("恢复读出 meta 不符: %+v", attrs)
	}
}

func contains(b []byte, s string) bool { return bytes.Contains(b, []byte(s)) }

// readTarFile 从 tar.gz 中按归档路径读出单个文件字节。
func readTarFile(t *testing.T, gzPath, want string) []byte {
	t.Helper()
	f, err := os.Open(gzPath)
	if err != nil {
		t.Fatalf("open gz: %v", err)
	}
	defer f.Close()
	gr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if h.Name != want {
			continue
		}
		body, err := io.ReadAll(tr)
		if err != nil {
			t.Fatalf("read %s: %v", want, err)
		}
		return body
	}
	t.Fatalf("归档中未找到 %s", want)
	return nil
}

// TestMetaInvisibleToSearchAndLLM 验证 name/proj meta 平时不进搜索索引、不进 LLM 上下文：
// 搜索缓存只索引 user/assistant 且跳过 Origin 非空的合成消息；buildHistory 过滤 role=meta；
// SDK procHistory 同样跳过 role=meta（源码已确认，这里断言落盘 meta 确为 role=meta）。
func TestMetaInvisibleToSearchAndLLM(t *testing.T) {
	uid, login := setupHistoryTest(t, 18931)
	const sid = "0190d5d0-1234-7000-8000-000invisible1"
	const home = "/home/xrfang/proj-invisible"
	dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, sid, uid, "invis")
	dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id, path, writable, is_home) VALUES (?, ?, 1, 1)`, sid, home)

	if err := setSessionMeta(uid, sid); err != nil {
		t.Fatalf("setSessionMeta: %v", err)
	}
	f, err := history.Folder(workDir)
	if err != nil {
		t.Fatalf("Folder: %v", err)
	}
	if err := f.Bind("users", login, sid, "history"); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if err := f.Append(openai.UserText("正常的用户问题")); err != nil {
		t.Fatalf("append: %v", err)
	}

	// 1) 搜索缓存：只含 user 正文，不含 meta 的 name/proj 值。
	rows, err := extractSearchCacheRows(uid, sid)
	if err != nil {
		t.Fatalf("extractSearchCacheRows: %v", err)
	}
	for _, r := range rows {
		if r.Role != "user" && r.Role != "assistant" {
			t.Errorf("搜索缓存出现非 user/assistant 行: role=%q", r.Role)
		}
		if contains([]byte(r.Content), home) || contains([]byte(r.Content), login) {
			t.Errorf("搜索缓存泄漏 meta: %q", r.Content)
		}
	}

	// 2) buildHistory（前端展示）：过滤 role=meta，不含 name/proj。
	all, err := f.Load()
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var metaMsgs int
	for _, m := range all {
		if m.Role == "meta" {
			metaMsgs++
		}
	}
	if metaMsgs == 0 {
		t.Fatal("期望落盘含 meta 消息，实际没有")
	}
	hms, _ := buildHistory(sid, all, 0, 100)
	for _, hm := range hms {
		if hm.Role == "meta" {
			t.Error("buildHistory 未过滤 meta 消息")
		}
		if contains([]byte(hm.Content), home) || contains([]byte(hm.Content), login) {
			t.Errorf("buildHistory 泄漏 meta: %q", hm.Content)
		}
	}

	// 3) LLM 上下文：meta 消息 Role=meta，SDK procHistory 明确跳过该 role。
	for _, m := range all {
		if m.Origin == "meta-attrs" && m.Role != "meta" {
			t.Fatalf("meta-attrs 消息 role 应为 meta，实际 %q（SDK 将不过滤）", m.Role)
		}
	}
}
