package serve

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// setupArchiveTest 用临时目录替换 workDir，返回归档根目录（<tmp>/archive/<login>）。
func setupArchiveTest(t *testing.T, login string) string {
	t.Helper()
	tmp := t.TempDir()
	oldWork := workDir
	workDir = tmp
	t.Cleanup(func() { workDir = oldWork })
	invalidateArchiveCache(login)
	t.Cleanup(func() { invalidateArchiveCache(login) })
	root := archiveRoot(login)
	return root
}

func writeTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
}

// writeTestArchive 现场生成 <date>.tar.gz，entries 为相对 date 的路径 -> 内容。
func writeTestArchive(t *testing.T, root, date string, entries map[string]string) string {
	t.Helper()
	p := filepath.Join(root, date+".tar.gz")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)
	for rel, body := range entries {
		name := date + "/" + rel
		if err := tw.WriteHeader(&tar.Header{
			Name: name, Size: int64(len(body)), Mode: 0644, Typeflag: tar.TypeReg,
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestArchiveScanAndStats(t *testing.T) {
	const login = "xrfang"
	root := setupArchiveTest(t, login)

	const (
		date1 = "2024-03-10"
		date2 = "2024-03-15"
		sidA  = "0190d5d0-0000-7000-8000-00000000000a"
		sidB  = "0190d5d0-0000-7000-8000-00000000000b"
		sidC  = "0190d5d0-0000-7000-8000-00000000000c"
	)

	// sidA：meta-attrs 多条 title，取最后一条；同时带 user 消息验证 meta 优先。
	histA := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"这条用户消息不应被采用"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"旧标题"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"最终标题"}]}`,
	}, "\n") + "\n"
	writeTestFile(t, filepath.Join(root, date1, sidA, "history.jsonl"), histA)
	writeTestFile(t, filepath.Join(root, date1, sidA, "uploads", "note.txt"), "hello")

	// sidB：无 meta title，回退首条 user：剥离 system-context、折叠换行/制表、截断 40 runes。
	longBody := "<system-context>系统上下文</system-context>\n\n" + strings.Repeat("字", 45) + "\n后半段"
	histB := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":` + jsonQuote(longBody) + `}]}`,
		`{"role":"user","content":[{"type":"text","text":"第二条用户消息忽略"}]}`,
		`not json garbage line`,
	}, "\n") + "\n"
	writeTestFile(t, filepath.Join(root, date1, sidB, "history.jsonl"), histB)

	// 非法命名条目应被跳过；合法文件非日期目录也应被跳过。
	writeTestFile(t, filepath.Join(root, "not-a-date.tar.gz"), "x")
	writeTestFile(t, filepath.Join(root, "stray-file"), "x")

	// sidC：打包在 tar.gz 内，含 meta title 与 uploads 文件。
	histC := strings.Join([]string{
		`{"role":"user","content":[{"type":"text","text":"打包会话用户消息"}]}`,
		`{"role":"meta","origin":"meta-attrs","content":[{"type":"title","text":"打包标题"}]}`,
	}, "\n") + "\n"
	tarPath := writeTestArchive(t, root, date2, map[string]string{
		sidC + "/history.jsonl": histC,
		sidC + "/uploads/a.txt": "tar-content",
	})

	days := archiveScan(login)
	if len(days) != 2 {
		t.Fatalf("archiveScan days=%d, want 2: %+v", len(days), days)
	}
	// 日期倒序
	if days[0].Date != date2 || days[1].Date != date1 {
		t.Fatalf("days order = [%s,%s], want [%s,%s]", days[0].Date, days[1].Date, date2, date1)
	}

	// 打包日期
	if !days[0].Packed {
		t.Errorf("day2.Packed=false, want true")
	}
	if len(days[0].Sessions) != 1 || days[0].Sessions[0].ID != sidC {
		t.Fatalf("day2 sessions = %+v, want single sidC", days[0].Sessions)
	}
	if got := days[0].Sessions[0].Title; got != "打包标题" {
		t.Errorf("sidC title=%q, want %q", got, "打包标题")
	}

	// 未打包日期
	if days[1].Packed {
		t.Errorf("day1.Packed=true, want false")
	}
	if len(days[1].Sessions) != 2 {
		t.Fatalf("day1 sessions=%+v, want 2", days[1].Sessions)
	}
	titles := map[string]string{}
	for _, s := range days[1].Sessions {
		titles[s.ID] = s.Title
	}
	if got := titles[sidA]; got != "最终标题" {
		t.Errorf("sidA title=%q, want %q", got, "最终标题")
	}
	wantB := strings.Repeat("字", 40) + "…"
	if got := titles[sidB]; got != wantB {
		t.Errorf("sidB title=%q, want %q", got, wantB)
	}

	// 统计
	wantBytes := int64(0)
	if info, err := os.Stat(tarPath); err == nil {
		wantBytes += info.Size()
	}
	filepath.WalkDir(filepath.Join(root, date1), func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			wantBytes += info.Size()
		}
		return nil
	})
	stat := archiveStats(login, days)
	if stat.Sessions != 3 {
		t.Errorf("stat.Sessions=%d, want 3", stat.Sessions)
	}
	if stat.Days != 2 {
		t.Errorf("stat.Days=%d, want 2", stat.Days)
	}
	if stat.SpanDays != 6 {
		t.Errorf("stat.SpanDays=%d, want 6", stat.SpanDays)
	}
	if stat.Bytes != wantBytes {
		t.Errorf("stat.Bytes=%d, want %d", stat.Bytes, wantBytes)
	}

	// archiveLoad 走缓存 + invalidateArchiveCache 可清缓存
	gotDays, gotStat := archiveLoad(login)
	if len(gotDays) != 2 || gotStat.Sessions != 3 {
		t.Errorf("archiveLoad = days:%d sessions:%d, want 2/3", len(gotDays), gotStat.Sessions)
	}
	invalidateArchiveCache(login)
	if gotDays, gotStat = archiveLoad(login); len(gotDays) != 2 || gotStat.Sessions != 3 {
		t.Errorf("archiveLoad after invalidate = days:%d sessions:%d", len(gotDays), gotStat.Sessions)
	}
}

// jsonQuote 把字符串编码为 JSON 字符串字面量（测试拼 jsonl 用）。
func jsonQuote(s string) string {
	var sb strings.Builder
	sb.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			sb.WriteString(`\"`)
		case '\\':
			sb.WriteString(`\\`)
		case '\n':
			sb.WriteString(`\n`)
		case '\r':
			sb.WriteString(`\r`)
		case '\t':
			sb.WriteString(`\t`)
		default:
			sb.WriteRune(r)
		}
	}
	sb.WriteByte('"')
	return sb.String()
}
