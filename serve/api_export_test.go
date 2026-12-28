package serve

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
)

// TestExportRoutes 路由级冒烟：登录态 POST 导出，断言 200、Content-Type=application/zip、
// Content-Disposition 前缀，以及 zip 内容（prefs 合成 PREF.md / skills 原样 + manifest）。
func TestExportRoutes(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(18931, tmp)
	register()
	hap.WithPanicLogger(func(mesg string, trace []string) {
		t.Logf("PANIC: %s\nTRACE:\n%s", mesg, trace)
	})

	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('boss','x',1,'Boss')`)
	bossUID := mustUserID(t, "boss")
	dev := bindTestDevice(t, bossUID)

	// 造数据：一个 pref、一个全局 skill（含附件）
	if err := savePref("", "exp-pref", "导出测试偏好", "偏好正文"); err != nil {
		t.Fatalf("savePref: %v", err)
	}
	sdir := skillBodyDir("", "exp-skill")
	os.MkdirAll(sdir, 0755)
	os.WriteFile(filepath.Join(sdir, "SKILL.md"), []byte("---\nname: exp-skill\ntitle: 导出技能\n---\n\n正文\n"), 0644)
	os.WriteFile(filepath.Join(sdir, "assets", "bin.dat"), []byte{0x00, 0x01, 0xFF}, 0644)
	os.MkdirAll(filepath.Dir(filepath.Join(sdir, "assets", "bin.dat")), 0755)
	os.WriteFile(filepath.Join(sdir, "assets", "bin.dat"), []byte{0x00, 0x01, 0xFF}, 0644)
	dbop.Exec(cf.DB(), `INSERT INTO skill (scope, name, description) VALUES ('', 'exp-skill', '导出技能')`)

	post := func(path, body string) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		serveDevice(http.DefaultServeMux, rr, req, dev)
		return rr
	}
	readZip := func(t *testing.T, rr *httptest.ResponseRecorder) map[string][]byte {
		t.Helper()
		zr, err := zip.NewReader(bytes.NewReader(rr.Body.Bytes()), int64(rr.Body.Len()))
		if err != nil {
			t.Fatalf("响应不是合法 zip: %v", err)
		}
		files := map[string][]byte{}
		for _, f := range zr.File {
			rc, _ := f.Open()
			b, _ := io.ReadAll(rc)
			rc.Close()
			files[f.Name] = b
		}
		return files
	}

	// prefs 导出
	rr := post("/api/prefs/export", `{"names":["exp-pref"]}`)
	if rr.Code != 200 {
		t.Fatalf("prefs 导出应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type 应为 application/zip，got %q", ct)
	}
	cd := rr.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="bty-export-prefs-`) {
		t.Errorf("Content-Disposition 前缀不符: %q", cd)
	}
	files := readZip(t, rr)
	if _, ok := files["exp-pref/PREF.md"]; !ok {
		t.Errorf("zip 缺 exp-pref/PREF.md: %v", fileNames(files))
	}
	if !bytes.Contains(files["exp-pref/PREF.md"], []byte("偏好正文")) {
		t.Errorf("PREF.md 应含正文")
	}
	if _, ok := files["manifest.json"]; ok {
		t.Errorf("prefs 导出不应含 manifest.json: %v", fileNames(files))
	}

	// skills 导出（含二进制附件，平铺无顶层目录、无 manifest）
	rr = post("/api/skills/export", `{"names":[{"name":"exp-skill"}]}`)
	if rr.Code != 200 {
		t.Fatalf("skills 导出应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	if ct := rr.Header().Get("Content-Type"); ct != "application/zip" {
		t.Errorf("Content-Type 应为 application/zip，got %q", ct)
	}
	cd = rr.Header().Get("Content-Disposition")
	if !strings.HasPrefix(cd, `attachment; filename="bty-export-skills-`) {
		t.Errorf("Content-Disposition 前缀不符: %q", cd)
	}
	files = readZip(t, rr)
	if _, ok := files["exp-skill/SKILL.md"]; !ok {
		t.Errorf("zip 缺 exp-skill/SKILL.md: %v", fileNames(files))
	}
	if got := files["exp-skill/assets/bin.dat"]; !bytes.Equal(got, []byte{0x00, 0x01, 0xFF}) {
		t.Errorf("二进制附件字节不一致: %v", got)
	}
	if _, ok := files["manifest.json"]; ok {
		t.Errorf("skills 导出不应含 manifest.json: %v", fileNames(files))
	}

	// 失败语义：不存在的条目 → 500（raw 模式下错误为文本）
	rr = post("/api/prefs/export", `{"names":["no-such-pref"]}`)
	if rr.Code != 500 {
		t.Errorf("导出不存在的 pref 应 500，got %d", rr.Code)
	}
	rr = post("/api/skills/export", `{"names":[{"name":"no-such-skill"}]}`)
	if rr.Code != 500 {
		t.Errorf("导出不存在的 skill 应 500，got %d", rr.Code)
	}

	// 未登录 → 拒绝
	req := httptest.NewRequest("POST", "/api/skills/export", strings.NewReader(`{"names":[]}`))
	rr2 := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr2, req, "")
	if rr2.Code == 200 {
		t.Errorf("未登录导出不应 200")
	}
}

// fileNames 返回 zip 文件名列表（测试报错用）。
func fileNames(files map[string][]byte) []string {
	names := make([]string, 0, len(files))
	for n := range files {
		names = append(names, n)
	}
	return names
}
