package serve

import (
	"bytes"
	"encoding/json"
	"fmt"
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

// TestSkillPrefCRUD 联调验证：skill/pref 管理 API 完整 CRUD 流程。
// 走真实 HTTP 路由（loadConfig + register + httptest），覆盖：
// 列表→新建→详情→编辑→本地扫描导入→删除，以及权限隔离。
// hap 业务错误统一 HTTP 200 + body code，断言只看 body.code。
func TestSkillPrefCRUD(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12999, tmp)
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
	aliceUID := mustUserID(t, "alice")
	aliceDev := bindTestDevice(t, aliceUID)

	// call 发请求并返回 (body.code, data)；dev 是 device uuid（认证凭据），body 为 JSON。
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
			Code int            `json:"code"`
			Data map[string]any `json:"data"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		return env.Code, env.Data
	}
	// callFull 额外返回 mesg：用于断言 403 等错误带上了用户可见的文案
	callFull := func(method, path, dev string, body map[string]any) (int, string) {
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
			Code int    `json:"code"`
			Mesg string `json:"mesg"`
		}
		if err := json.Unmarshal(rr.Body.Bytes(), &env); err != nil {
			t.Fatalf("解码响应失败: %v\nbody=%s", err, rr.Body.String())
		}
		return env.Code, env.Mesg
	}

	strSlice := func(v any) []string {
		if v == nil {
			return nil
		}
		raw, _ := json.Marshal(v)
		var out []string
		_ = json.Unmarshal(raw, &out)
		return out
	}
	strOf := func(v any) string {
		if v == nil {
			return ""
		}
		s, _ := v.(string)
		return s
	}

	// ---------- skills：空列表 → 新建 → 详情 ----------
	if code, data := call("GET", "/api/skills", adminDev, nil); code != 200 {
		t.Fatalf("空列表应成功，got code=%d", code)
	} else if n := len(data["skills"].([]any)); n != 0 {
		t.Fatalf("初始 skills 应为空，got %d 条", n)
	}

	code, data := call("POST", "/api/skills", adminDev, map[string]any{
		"name": "web-research", "description": "网页调研", "body": "调研网页内容的方法",
	})
	if code != 200 {
		t.Fatalf("新建 skill 应成功，got code=%d data=%v", code, data)
	}
	if got := strOf(data["name"]); got != "web-research" {
		t.Fatalf("新建返回 name=%q", got)
	}
	// 文件系统：SKILL.md 落盘且 frontmatter 完整
	md := filepath.Join(tmp, "skills", "web-research", "SKILL.md")
	raw, err := os.ReadFile(md)
	if err != nil {
		t.Fatalf("SKILL.md 应已落盘: %v", err)
	}
	content := string(raw)
	for _, want := range []string{"name: web-research", "description: 网页调研", "调研网页内容的方法"} {
		if !bytes.Contains([]byte(content), []byte(want)) {
			t.Errorf("SKILL.md 缺 %q，实际:\n%s", want, content)
		}
	}

	code, data = call("GET", "/api/skills/web-research", adminDev, nil)
	if code != 200 {
		t.Fatalf("详情应成功，got code=%d", code)
	}
	if got := strOf(data["body"]); got != "调研网页内容的方法" {
		t.Fatalf("详情 body=%q", got)
	}
	if files := strSlice(data["files"]); len(files) != 1 || files[0] != "SKILL.md" {
		t.Fatalf("详情 files=%v，应只含 SKILL.md", files)
	}

	// ---------- skills：编辑（description/body 变化） ----------
	code, data = call("POST", "/api/skills", adminDev, map[string]any{
		"name": "web-research", "description": "网页调研v2", "body": "正文v2",
	})
	if code != 200 {
		t.Fatalf("编辑 skill 应成功，got code=%d", code)
	}
	code, data = call("GET", "/api/skills/web-research", adminDev, nil)
	if code != 200 {
		t.Fatalf("编辑后详情应成功，got code=%d", code)
	}
	if got := strOf(data["description"]); got != "网页调研v2" {
		t.Errorf("编辑后 description=%q，应为 网页调研v2", got)
	}
	if got := strOf(data["body"]); got != "正文v2" {
		t.Errorf("编辑后 body=%q", got)
	}

	// ---------- 本地扫描：未入索引目录出现为候选 ----------
	localDir := filepath.Join(tmp, "skills", "local-only")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	localMD := "---\nname: local-only\ndescription: 本地技能\n---\n本地正文\n"
	if err := os.WriteFile(filepath.Join(localDir, "SKILL.md"), []byte(localMD), 0o644); err != nil {
		t.Fatal(err)
	}
	code, data = call("GET", "/api/skills/scan", adminDev, nil)
	if code != 200 {
		t.Fatalf("扫描应成功，got code=%d", code)
	}
	cands := data["candidates"].([]any)
	// 候选=全部目录（按名称升序）：local-only 未入索引 conflict=false；web-research 已入索引 conflict=true
	if len(cands) != 2 {
		t.Fatalf("扫描候选应为 2 个，got %d: %v", len(cands), cands)
	}
	c0 := cands[0].(map[string]any)
	if strOf(c0["name"]) != "local-only" || strOf(c0["description"]) != "本地技能" {
		t.Errorf("候选解析错误: %v", c0)
	}
	if c0["conflict"] != false {
		t.Errorf("候选 conflict 应为 false，got %v", c0["conflict"])
	}
	c1 := cands[1].(map[string]any)
	if strOf(c1["name"]) != "web-research" || c1["conflict"] != true {
		t.Errorf("web-research 应标记 conflict=true: %v", c1)
	}

	// 导入候选（已知缺口：scan 不含 body，导入后正文被清空，仅验证索引与元数据）
	code, data = call("POST", "/api/skills", adminDev, map[string]any{
		"name": "local-only", "description": "本地技能", "body": "",
	})
	if code != 200 {
		t.Fatalf("导入候选应成功，got code=%d data=%v", code, data)
	}

	// ---------- prefs：新建 → 列表 → 详情，用户隔离 ----------
	code, data = call("POST", "/api/prefs", adminDev, map[string]any{
		"name": "my-pref", "description": "我的偏好", "content": "偏好正文",
	})
	if code != 200 {
		t.Fatalf("新建 pref 应成功，got code=%d data=%v", code, data)
	}
	code, data = call("POST", "/api/prefs", aliceDev, map[string]any{
		"uid": aliceUID, "name": "alice-pref", "description": "爱丽丝偏好", "content": "A",
	})
	if code != 200 {
		t.Fatalf("alice 新建 pref 应成功，got code=%d data=%v", code, data)
	}
	code, data = call("GET", "/api/prefs?uid=0", adminDev, nil)
	if code != 200 {
		t.Fatalf("admin 全局列表应成功，got code=%d", code)
	} else if prefs := data["prefs"].([]any); len(prefs) != 1 || prefs[0].(map[string]any)["name"] != "my-pref" {
		t.Fatalf("全局列表=%v，应只含 my-pref", prefs)
	}
	code, data = call("GET", "/api/prefs?uid="+itoa(aliceUID), aliceDev, nil)
	if code != 200 {
		t.Fatalf("alice 自己列表应成功，got code=%d", code)
	} else if prefs := data["prefs"].([]any); len(prefs) != 2 || prefs[0].(map[string]any)["name"] != "alice-pref" || prefs[1].(map[string]any)["name"] != "my-pref" {
		t.Fatalf("alice 列表=%v，应含 alice-pref（本人）与 my-pref（全局行共享）", prefs)
	}
	code, data = call("GET", "/api/prefs/my-pref?uid=0", adminDev, nil)
	if code != 200 {
		t.Fatalf("pref 详情应成功，got code=%d", code)
	} else if strOf(data["body"]) != "偏好正文" {
		t.Fatalf("pref 详情 body=%q", strOf(data["body"]))
	}

	// ---------- 权限隔离 ----------
	if code, _ := call("POST", "/api/skills", aliceDev, map[string]any{
		"name": "hack", "description": "", "body": "",
	}); code != 403 {
		t.Errorf("非 admin 写 skill 应 403，got %d", code)
	}
	// 403 必须带用户可见文案，前端才能弹toast而不是干巴巴的 HTTP 403
	if code, mesg := callFull("POST", "/api/skills", aliceDev, map[string]any{
		"name": "hack", "description": "", "body": "",
	}); code != 403 || mesg == "" {
		t.Errorf("非 admin 写 skill 应 403 且带 mesg，got code=%d mesg=%q", code, mesg)
	}
	if code, _ := call("GET", "/api/skills", aliceDev, nil); code != 200 {
		t.Errorf("非 admin 读 skill 应 200，got %d", code)
	}
	if code, _ := call("DELETE", "/api/skills/web-research", aliceDev, nil); code != 403 {
		t.Errorf("非 admin 删 skill 应 403，got %d", code)
	}
	if code, mesg := callFull("DELETE", "/api/skills/web-research", aliceDev, nil); code != 403 || mesg == "" {
		t.Errorf("非 admin 删 skill 应 403 且带 mesg，got code=%d mesg=%q", code, mesg)
	}
	// 项目分区（scope 非空）人人可写：非 admin 存/删项目 skill 应成功
	projDir := filepath.Join(tmp, "some-project")
	os.MkdirAll(projDir, 0o755)
	if code, _ := call("POST", "/api/skills", aliceDev, map[string]any{
		"name": "proj-skill", "description": "项目技能", "body": "正文", "scope": projDir,
	}); code != 200 {
		t.Errorf("非 admin 存项目分区 skill 应 200，got %d", code)
	}
	if code, _ := call("DELETE", "/api/skills/proj-skill?scope="+projDir, aliceDev, nil); code != 200 {
		t.Errorf("非 admin 删项目分区 skill 应 200，got %d", code)
	}
	// scope 指向不存在的目录直接 400（resolveScope 的路径校验）
	if code, _ := call("POST", "/api/skills", aliceDev, map[string]any{
		"name": "ghost-skill", "description": "", "body": "", "scope": filepath.Join(tmp, "nope"),
	}); code != 400 {
		t.Errorf("scope 不存在时应 400，got %d", code)
	}
	if code, _ := call("GET", "/api/skills", "", nil); code != 401 {
		t.Errorf("未登录读 skill 应 401，got %d", code)
	}
	if code, _ := call("GET", "/api/prefs?uid="+itoa(adminUID), aliceDev, nil); code != 403 {
		t.Errorf("非 admin 看别人 pref 应 403，got %d", code)
	}
	if code, _ := call("POST", "/api/prefs", aliceDev, map[string]any{
		"uid": adminUID, "name": "hack-pref", "description": "", "content": "",
	}); code != 403 {
		t.Errorf("非 admin 写别人 pref 应 403，got %d", code)
	}
	// 非 admin 的 uid 被强制改写为本人：删全局行走墓碑语义（压制本人视图，全局行不删）
	if code, _ := call("DELETE", "/api/prefs/my-pref?uid=0", aliceDev, nil); code != 200 {
		t.Errorf("非 admin 删全局 pref 应落墓碑返回 200，got %d", code)
	}
	// 非 admin 传 0 = 自己：应列出自己的 pref
	if code, data := call("GET", "/api/prefs?uid=0", aliceDev, nil); code != 200 {
		t.Errorf("非 admin 传 uid=0 应视为自己并成功，got %d", code)
	} else if prefs := data["prefs"].([]any); len(prefs) != 1 || prefs[0].(map[string]any)["name"] != "alice-pref" {
		t.Errorf("非 admin uid=0 列表=%v，应只含 alice-pref", prefs)
	}

	// ---------- 列表字段 ----------
	code, data = call("GET", "/api/skills", adminDev, nil)
	if code != 200 {
		t.Fatalf("列表失败 code=%d", code)
	}
	var found bool
	for _, s := range data["skills"].([]any) {
		m := s.(map[string]any)
		if m["name"] == "web-research" {
			found = true
			if _, has := m["usage"]; !has {
				t.Errorf("列表响应应含 usage 字段")
			}
			if _, has := m["rank"]; !has {
				t.Errorf("列表响应应含 rank 字段")
			}
		}
	}
	if !found {
		t.Errorf("web-research 应出现在列表中")
	}

	// ---------- 配额：pref 超上限硬出错 ----------
	for i := range 199 {
		if code, _ := call("POST", "/api/prefs?uid="+itoa(aliceUID), aliceDev, map[string]any{
			"name": fmt.Sprintf("bulk-%03d", i), "description": "批量条目", "content": "x",
		}); code != 200 {
			t.Fatalf("批量建 pref #%d 失败 code=%d", i, code)
		}
	}
	if code, _ := call("POST", "/api/prefs?uid="+itoa(aliceUID), aliceDev, map[string]any{
		"name": "over-quota", "description": "超额条目", "content": "x",
	}); code != 400 {
		t.Errorf("pref 超 200 条应 400，got %d", code)
	}
	// 更新既有条目不受配额限制
	if code, _ := call("POST", "/api/prefs?uid="+itoa(aliceUID), aliceDev, map[string]any{
		"name": "bulk-000", "description": "批量条目", "content": "updated",
	}); code != 200 {
		t.Errorf("更新既有 pref 不应受配额限制，got %d", code)
	}

	// ---------- 删除（连目录删；pref 级联删关联） ----------
	if code, _ := call("DELETE", "/api/skills/web-research", adminDev, nil); code != 200 {
		t.Fatalf("删除 skill 应成功，got code=%d", code)
	}
	if _, err := os.Stat(filepath.Join(tmp, "skills", "web-research")); !os.IsNotExist(err) {
		t.Errorf("删除后目录应删除，err=%v", err)
	}
	if code, _ := call("DELETE", "/api/skills/local-only", adminDev, nil); code != 200 {
		t.Fatalf("删除导入 skill 应成功，got code=%d", code)
	}
	if code, _ := call("DELETE", "/api/prefs/my-pref?uid=0", adminDev, nil); code != 200 {
		t.Fatalf("删除 my-pref 应成功，got code=%d", code)
	}
	if code, _ := call("DELETE", "/api/prefs/alice-pref?uid="+itoa(aliceUID), aliceDev, nil); code != 200 {
		t.Fatalf("删除 alice-pref 应成功，got code=%d", code)
	}

	// 收尾自检：列表清空
	code, data = call("GET", "/api/skills", adminDev, nil)
	if n := len(data["skills"].([]any)); n != 0 {
		t.Errorf("删除后 skills 应为空，got %d", n)
	}

	// ---------- 边界：非法名称 / 不存在 ----------
	if code, _ := call("POST", "/api/skills", adminDev, map[string]any{
		"name": "Bad_Name!", "description": "", "body": "",
	}); code != 400 {
		t.Errorf("非法名称应 400，got %d", code)
	}
	if code, _ := call("GET", "/api/skills/not-exist", adminDev, nil); code != 404 {
		t.Errorf("不存在的详情应 404，got %d", code)
	}
	if code, _ := call("DELETE", "/api/skills/not-exist", adminDev, nil); code != 404 {
		t.Errorf("删除不存在应 404，got %d", code)
	}
}

// mustUserID 按 login 查用户 id，不存在即失败。
func mustUserID(t *testing.T, login string) uint64 {
	t.Helper()
	row := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login)
	if row == nil {
		t.Fatalf("用户 %s 不存在", login)
	}
	return row.Uint("id")
}

// itoa 是 strconv.FormatInt 的测试内简写。
func itoa(v uint64) string {
	if v == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

// TestRenderSkillPrefList 验证清单区渲染：rank 取舍 top-50 截断、渲染顺序 kind+name、空数据返回空串。
func TestRenderSkillPrefList(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12998, tmp)
	register()

	// 空数据：返回空串
	if s := renderSkillPrefList("alice", tmp); s != "" {
		t.Fatalf("empty db should render empty, got %q", s)
	}

	// 造 55 条 pref（rank 1..55，模拟物化后状态），验证 top-50 截断与排序
	for i := 1; i <= 55; i++ {
		savePref("alice", fmt.Sprintf("p%02d", i), fmt.Sprintf("标题%d", i), "body")
		dbop.Exec(cf.DB(), `UPDATE pref SET rank=? WHERE login='alice' AND name=?`, i, fmt.Sprintf("p%02d", i))
	}
	s := renderSkillPrefList("alice", tmp)
	if !strings.Contains(s, "- p01: 标题1") || strings.Contains(s, "p51") {
		t.Fatalf("top-50 截断或排序错误:\n%s", s)
	}
	if !strings.Contains(s, "skill_load") || !strings.Contains(s, "pref_load") {
		t.Fatalf("缺少机制说明行:\n%s", s)
	}

	// skill 条目混排：项目分区 skill 应排在 pref 组之前
	dir := filepath.Join(tmp, ".botany", "skills", "alpha")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: alpha\ndescription: 项目技能\n---\n正文"), 0644)
	rebuildSkillIndex(tmp)
	s = renderSkillPrefList("alice", tmp)
	if !strings.Contains(s, "- alpha: 项目技能") {
		t.Fatalf("skill 条目缺失:\n%s", s)
	}
	// 全局同名条目被项目条目 shadow；不同名全局条目仍可见
	gdir := filepath.Join(skillsRoot(), "alpha")
	os.MkdirAll(gdir, 0755)
	os.WriteFile(filepath.Join(gdir, "SKILL.md"), []byte("---\nname: alpha\ndescription: 全局技能\n---\n正文"), 0644)
	bdir := filepath.Join(skillsRoot(), "beta")
	os.MkdirAll(bdir, 0755)
	os.WriteFile(filepath.Join(bdir, "SKILL.md"), []byte("---\nname: beta\ndescription: 全局另技\n---\n正文"), 0644)
	rebuildSkillIndex("")
	rebuildSkillIndex(tmp)
	s = renderSkillPrefList("alice", tmp)
	if !strings.Contains(s, "- alpha: 项目技能") || strings.Contains(s, "全局技能") {
		t.Fatalf("项目条目应 shadow 全局同名条目:\n%s", s)
	}
	if !strings.Contains(s, "- beta: 全局另技") {
		t.Fatalf("未 shadow 的全局条目应可见:\n%s", s)
	}
	if strings.Index(s, "- alpha") > strings.Index(s, "- p01") {
		t.Fatalf("项目 skill 应排在 pref 之前:\n%s", s)
	}
}
