package serve

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// mkImportZip 生成导入测试用 zip：files 为 zip 内路径→内容（目录条目自动省略）。
func mkImportZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		w.Write([]byte(content))
	}
	zw.Close()
	return buf.Bytes()
}

// importMultipart 把 zip 与可选 decisions 打成 multipart body。
func importMultipart(t *testing.T, zipData []byte, decisions string) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, _ := mw.CreateFormFile("file", "import.zip")
	fw.Write(zipData)
	if decisions != "" {
		mw.WriteField("decisions", decisions)
	}
	mw.Close()
	return &body, mw.FormDataContentType()
}

// postImport 以指定设备登录态 POST multipart 到 path，返回响应。
func postImport(t *testing.T, dev, path string, zipData []byte, decisions string) *httptest.ResponseRecorder {
	t.Helper()
	body, ctype := importMultipart(t, zipData, decisions)
	req := httptest.NewRequest("POST", path, body)
	req.Header.Set("Content-Type", ctype)
	rr := httptest.NewRecorder()
	serveDevice(http.DefaultServeMux, rr, req, dev)
	return rr
}

type importEnv struct {
	Code int `json:"code"`
	Data struct {
		Entries []importEntry  `json:"entries"`
		Report  []importResult `json:"report"`
	} `json:"data"`
	Mesg string `json:"mesg"`
}

const prefMD = "---\nname: %s\ntitle: %s\n---\n\n正文\n"
const skillMD = "---\nname: %s\ndescription: %s\n---\n\n正文\n"

// setupImportTest 建测试环境：admin boss + 普通用户 alice，返回两者 device。
func setupImportTest(t *testing.T) (bossDev, aliceDev string) {
	t.Helper()
	loadConfig(18977, t.TempDir())
	register()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('boss','x',1,'Boss')`)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('alice','x',0,'Alice')`)
	bossDev = bindTestDevice(t, mustUserID(t, "boss"))
	aliceDev = bindTestDevice(t, mustUserID(t, "alice"))
	return bossDev, aliceDev
}

// TestImportPreview 覆盖预览：单层解包、隐藏文件忽略、判型与 invalid、
// 目录名≠name、admin/普通用户 pref 落区、普通用户 skill 权限不足、冲突标记。
func TestImportPreview(t *testing.T) {
	bossDev, aliceDev := setupImportTest(t)

	// 预置冲突源：全局 pref imp-cf 与全局 skill imp-sk
	savePref("", "imp-cf", "已有偏好", "旧正文")
	sdir := skillBodyDir("", "imp-sk")
	dbop.Exec(cf.DB(), `INSERT INTO skill (scope, name, description) VALUES ('', 'imp-sk', '已有技能')`)
	_ = sdir

	files := map[string]string{
		// 单层解包：所有路径包一层 wrap/，内部仍按顶层条目分组
		"wrap/imp-a/PREF.md":      "---\nname: imp-a\ntitle: 偏好甲\n---\n\n正文甲\n",
		"wrap/imp-b/SKILL.md":     "---\nname: imp-b\ndescription: 技能乙\n---\n\n正文乙\n",
		"wrap/imp-b/extra.txt":    "附件",
		"wrap/imp-cf/PREF.md":     "---\nname: imp-cf\ntitle: 冲突偏好\n---\n\n新正文\n",
		"wrap/imp-sk/SKILL.md":    "---\nname: imp-sk\ndescription: 冲突技能\n---\n\n新正文\n",
		"wrap/imp-bad/PREF.md":    "---\nname: imp-bad\ntitle: 双MD\n---\n\n正文\n",
		"wrap/imp-bad/SKILL.md":   "---\nname: imp-bad\ndescription: 双MD\n---\n\n正文\n",
		"wrap/imp-noT/PREF.md":    "---\nname: imp-noT\n---\n\n正文\n",
		"wrap/imp-empty/other.md": "无 MD",
		"wrap/.hidden/PREF.md":    "---\nname: hidden\ntitle: 隐藏\n---\n\n正文\n",
		"wrap/imp-a/.DS_Store":    "junk",
	}
	zipData := mkImportZip(t, files)

	// admin 预览
	rr := postImport(t, bossDev, "/api/import/preview", zipData, "")
	if rr.Code != 200 {
		t.Fatalf("admin 预览应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var env importEnv
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	byName := map[string]importEntry{}
	for _, e := range env.Data.Entries {
		byName[e.Name] = e
	}
	// 隐藏条目与顶层散文件：散文件以文件名成组报告为 invalid，.hidden 目录整体忽略
	if _, ok := byName["hidden"]; ok {
		t.Errorf("隐藏目录应被忽略: %+v", byName)
	}
	e := byName["imp-a"]
	if e.Type != "pref" || e.Status != "new" || e.Target != "global" || e.Title != "偏好甲" {
		t.Errorf("imp-a 预览错误: %+v", e)
	}
	if e := byName["imp-b"]; e.Type != "skill" || e.Status != "new" || e.Target != "global" {
		t.Errorf("imp-b 预览错误: %+v", e)
	}
	if e := byName["imp-cf"]; e.Status != "conflict" || e.ConflictTitle != "已有偏好" {
		t.Errorf("imp-cf 应 conflict: %+v", e)
	}
	if e := byName["imp-sk"]; e.Status != "conflict" || e.ConflictTitle != "已有技能" {
		t.Errorf("imp-sk 应 conflict: %+v", e)
	}
	if e := byName["imp-bad"]; e.Status != "invalid" || !strings.Contains(e.Reason, "同时包含") {
		t.Errorf("双 MD 应 invalid: %+v", e)
	}
	if e := byName["imp-noT"]; e.Status != "invalid" || !strings.Contains(e.Reason, "name 或 title") {
		t.Errorf("缺 title 应 invalid: %+v", e)
	}
	if e := byName["imp-empty"]; e.Status != "invalid" {
		t.Errorf("无 MD 条目应 invalid: %+v", e)
	}
	if e, ok := byName["loose-file.txt"]; ok {
		t.Errorf("wrap zip 不应含散文件条目: %+v", e)
	}

	// 顶层散文件单独验证：不在任何条目目录内，按 invalid 报告（错误禁止静默）
	rr = postImport(t, bossDev, "/api/import/preview", mkImportZip(t, map[string]string{"loose.txt": "x"}), "")
	env = importEnv{}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Entries) != 1 || env.Data.Entries[0].Name != "loose.txt" || env.Data.Entries[0].Status != "invalid" {
		t.Errorf("顶层散文件应按 invalid 报告: %+v", env.Data.Entries)
	}

	// 单条目目录 zip（solo/ 直接含 PREF.md）：本身就是条目，不应被剥离
	rr = postImport(t, bossDev, "/api/import/preview", mkImportZip(t, map[string]string{
		"solo/PREF.md": "---\nname: solo-p\ntitle: 单条目\n---\n\n正文\n",
	}), "")
	env = importEnv{}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(env.Data.Entries) != 1 || env.Data.Entries[0].Name != "solo-p" || env.Data.Entries[0].Type != "pref" || env.Data.Entries[0].Status != "new" {
		t.Errorf("单条目目录 zip 应识别为 pref 条目: %+v", env.Data.Entries)
	}

	// 普通用户预览：pref 落 personal，skill 权限不足
	rr = postImport(t, aliceDev, "/api/import/preview", zipData, "")
	if rr.Code != 200 {
		t.Fatalf("alice 预览应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	env = importEnv{}
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}
	byName = map[string]importEntry{}
	for _, e := range env.Data.Entries {
		byName[e.Name] = e
	}
	if e := byName["imp-a"]; e.Target != "personal" || e.Status != "new" {
		t.Errorf("普通用户 pref 应落 personal: %+v", e)
	}
	if e := byName["imp-b"]; e.Status != "permission-denied" || !strings.Contains(e.Reason, "管理员") {
		t.Errorf("普通用户 skill 应 permission-denied: %+v", e)
	}
	if e := byName["imp-cf"]; e.Status != "new" {
		t.Errorf("alice 区域无同名 pref，不应 conflict: %+v", e)
	}
}

// TestImportExecute 覆盖执行：冲突 skip/overwrite、部分成功报告、
// invalid/permission-denied 记失败、pref/skill 实际落库。
func TestImportExecute(t *testing.T) {
	bossDev, aliceDev := setupImportTest(t)

	savePref("", "ex-cf", "旧标题", "旧正文")
	// ex-sk 用真实目录 + 索引行（rebuildSkillIndex 会按文件系统重建，纯 INSERT 行会被清掉）
	sdir := skillBodyDir("", "ex-sk")
	os.MkdirAll(sdir, 0o755)
	os.WriteFile(filepath.Join(sdir, "SKILL.md"), []byte("---\nname: ex-sk\ndescription: 旧技能\n---\n\n正文\n"), 0o644)
	dbop.Exec(cf.DB(), `INSERT INTO skill (scope, name, description) VALUES ('', 'ex-sk', '旧技能')`)

	files := map[string]string{
		"ex-new/PREF.md": "---\nname: ex-new\ntitle: 新偏好\n---\n\n新正文\n",
		"ex-cf/PREF.md":  "---\nname: ex-cf\ntitle: 覆盖标题\n---\n\n覆盖正文\n",
		"ex-sk/SKILL.md": "---\nname: ex-sk\ndescription: 覆盖技能\n---\n\n技能正文\n",
		"ex-bad/PREF.md": "---\nname: ex-bad\n---\n\n正文\n",
		"ex-no/SKILL.md": "---\nname: ex-no\ndescription: 无权限\n---\n\n正文\n",
	}
	zipData := mkImportZip(t, files)

	// admin 执行：ex-cf 冲突缺省 skip，其余成功；invalid/permission-denied 记失败
	rr := postImport(t, bossDev, "/api/import", zipData, "")
	if rr.Code != 200 {
		t.Fatalf("admin 执行应 200，got %d: %s", rr.Code, rr.Body.String())
	}
	var env importEnv
	if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v body=%s", err, rr.Body.String())
	}
	rep := map[string]importResult{}
	for _, r := range env.Data.Report {
		rep[r.Name] = r
	}
	if r := rep["ex-new"]; r.Result != "success" {
		t.Errorf("ex-new 应 success: %+v", r)
	}
	if r := rep["ex-cf"]; r.Result != "skipped" {
		t.Errorf("冲突缺省应 skipped: %+v", r)
	}
	if r := rep["ex-sk"]; r.Result != "skipped" {
		t.Errorf("skill 冲突缺省同样应 skipped: %+v", r)
	}
	if r := rep["ex-no"]; r.Result != "success" {
		t.Errorf("admin 导入 skill 不受权限限制，应 success: %+v", r)
	}
	// skip 未落库，ex-new 已落库
	if row := dbop.QueryRow(cf.DB(), `SELECT title FROM pref WHERE login='' AND name='ex-cf'`); row == nil || row.Str("title") != "旧标题" {
		t.Errorf("skip 后 ex-cf 应保持旧标题")
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT title FROM pref WHERE login='' AND name='ex-new'`); row == nil || row.Str("title") != "新偏好" {
		t.Errorf("ex-new 应落全局行")
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT description FROM skill WHERE scope='' AND name='ex-sk'`); row == nil || row.Str("description") != "旧技能" {
		t.Errorf("skip 后 ex-sk 应保持旧描述")
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT description FROM skill WHERE scope='' AND name='ex-no'`); row == nil || row.Str("description") != "无权限" {
		t.Errorf("admin 导入 ex-no 应落库")
	}

	// decisions=overwrite：冲突被覆盖
	rr = postImport(t, bossDev, "/api/import", zipData, `{"ex-cf":"overwrite"}`)
	env = importEnv{}
	json.Unmarshal(rr.Body.Bytes(), &env)
	rep = map[string]importResult{}
	for _, r := range env.Data.Report {
		rep[r.Name] = r
	}
	if r := rep["ex-cf"]; r.Result != "success" {
		t.Errorf("overwrite 后应 success: %+v", r)
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT title FROM pref WHERE login='' AND name='ex-cf'`); row == nil || row.Str("title") != "覆盖标题" {
		t.Errorf("overwrite 后 ex-cf 应为新标题")
	}

	// 普通用户执行：pref 落本人区域，skill 记失败（错误禁止静默）
	// 用独立 zip：ex-al-sk 仅出现在 alice 的请求中，避免与 admin 已导入的 ex-no 混淆
	aliceZip := mkImportZip(t, map[string]string{
		"ex-al-p/PREF.md":   "---\nname: ex-al-p\ntitle: 甲的偏好\n---\n\n正文\n",
		"ex-al-sk/SKILL.md": "---\nname: ex-al-sk\ndescription: 甲的技能\n---\n\n正文\n",
	})
	rr = postImport(t, aliceDev, "/api/import", aliceZip, "")
	env = importEnv{}
	json.Unmarshal(rr.Body.Bytes(), &env)
	rep = map[string]importResult{}
	for _, r := range env.Data.Report {
		rep[r.Name] = r
	}
	if r := rep["ex-al-p"]; r.Result != "success" {
		t.Errorf("alice 导入 ex-al-p 应 success: %+v", r)
	}
	if r := rep["ex-al-sk"]; r.Result != "failed" {
		t.Errorf("alice 导入 skill 应 failed: %+v", r)
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref WHERE login='alice' AND name='ex-al-p'`); row == nil {
		t.Errorf("alice 导入应落本人区域")
	}
	if row := dbop.QueryRow(cf.DB(), `SELECT 1 FROM skill WHERE scope='' AND name='ex-al-sk'`); row != nil {
		t.Errorf("alice 不应写入全局 skill")
	}
}

// TestImportZipLimits 覆盖：非 zip 报错、zip 超 50MB 报错、zip-slip 拒绝。
func TestImportZipLimits(t *testing.T) {
	bossDev, _ := setupImportTest(t)

	// 非 zip 内容：HTTP 200 + 信封 code=400（错误禁止静默）
	rr := postImport(t, bossDev, "/api/import/preview", []byte("not a zip"), "")
	var badEnv importEnv
	json.Unmarshal(rr.Body.Bytes(), &badEnv)
	if badEnv.Code == 200 {
		t.Errorf("非 zip 应报错: %s", rr.Body.String())
	}

	// 超 50MB（parseImportZip 入口长度检查，直接构造超限字节）
	big := make([]byte, importSizeLimit+1)
	if _, _, err := parseImportZip(big, "boss", true); err == nil {
		t.Errorf("超 50MB 应报错")
	}

	// zip-slip：条目内路径含 .. 段
	zipData := mkImportZip(t, map[string]string{
		"evil/PREF.md": "---\nname: evil\ntitle: 恶意\n---\n\n正文\n",
	})
	// 手工追加一个含 .. 的条目
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	w, _ := zw.Create("evil/sub/../escape.txt")
	w.Write([]byte("escape"))
	zw.Close()
	slip := append(zipData, buf.Bytes()...)
	rr = postImport(t, bossDev, "/api/import/preview", slip, "")
	var env importEnv
	json.Unmarshal(rr.Body.Bytes(), &env)
	if env.Code != 200 {
		t.Fatalf("zip-slip 预览应 200（按 invalid 条目报告），code=%d", env.Code)
	}
	found := false
	for _, e := range env.Data.Entries {
		if e.Status == "invalid" && strings.Contains(e.Reason, "..") {
			found = true
		}
	}
	if !found {
		t.Errorf("zip-slip 条目应被标记 invalid: %+v", env.Data.Entries)
	}
}
