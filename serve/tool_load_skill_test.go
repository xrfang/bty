package serve

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai/tool"
)

// loadSkillExec 执行 skill_load 工具并解析响应 JSON。
func loadSkillExec(t *testing.T, tl *tool.Tool, name string, file ...string) map[string]any {
	t.Helper()
	args, _ := json.Marshal(loadSkillArgs{Name: name, File: strings.Join(file, "")})
	parts, err := tl.Exec(context.Background(), string(args))
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(parts) == 0 {
		t.Fatal("无响应")
	}
	tc := parts[0].Text
	var out map[string]any
	if err := json.Unmarshal([]byte(tc), &out); err != nil {
		t.Fatalf("解码: %v\n%s", err, tc)
	}
	return out
}

// TestLoadSkillTool 覆盖：skill 项目分区优先、not_found 跨类提示、invalid 参数。
func TestLoadSkillTool(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12998, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO pref (login, name, title, body) VALUES
		('alice', 'style', '写作风格', '简洁优先'),
		('bob', 'style', 'Bob 风格', '冗长优先')`)

	// skill：全局 + 项目分区同名，项目分区应优先
	gRoot := skillsRoot()
	os.MkdirAll(filepath.Join(gRoot, "deploy"), 0755)
	os.WriteFile(filepath.Join(gRoot, "deploy", "SKILL.md"),
		[]byte("---\nname: deploy\ndescription: 全局部署\n---\nglobal-body"), 0644)
	proj := filepath.Join(tmp, "proj", ".botany", "skills", "deploy")
	os.MkdirAll(proj, 0755)
	os.WriteFile(filepath.Join(proj, "SKILL.md"),
		[]byte("---\nname: deploy\ndescription: 项目部署\n---\nproject-body"), 0644)
	rebuildSkillIndex("")
	rebuildSkillIndex(filepath.Join(tmp, "proj"))

	sid := "sess-1"
	tl := newLoadSkillTool("alice", filepath.Join(tmp, "proj"), sid)

	// skill：项目分区优先；正文随响应返回，kind:name 记入 idx
	out := loadSkillExec(t, tl, "deploy")
	if out["ok"] != true || out["loaded"] != true || out["message"] == nil || out["message"] == "" {
		t.Fatalf("skill 响应应为提醒句: %v", out)
	}
	if body, _ := out["content"].(string); body != "project-body" {
		t.Fatalf("响应 content 应为项目分区 skill 正文: %v", out)
	}
	if files, _ := out["files"].([]any); len(files) != 0 {
		t.Fatalf("无附件时 files 应为空数组: %v", out)
	}
	idxData, err := os.ReadFile(loadIdxPath("alice", sid))
	if err != nil {
		t.Fatalf("pref_skill.idx 应存在: %v", err)
	}
	if !strings.Contains(string(idxData), "skill:deploy") {
		t.Fatalf("idx 应含 skill:deploy: %s", idxData)
	}
	// 重建时项目分区优先，正文取 project-body
	if err := rebuildLoadCtx("alice", filepath.Join(tmp, "proj"), sid); err != nil {
		t.Fatal(err)
	}
	ctxData, err := os.ReadFile(loadCtxPath("alice", sid))
	if err != nil {
		t.Fatalf("pref_skill.ctx 应存在: %v", err)
	}
	if !strings.Contains(string(ctxData), `"kind":"skill"`) || !strings.Contains(string(ctxData), `"name":"deploy"`) ||
		!strings.Contains(string(ctxData), "project-body") {
		t.Fatalf("pref_skill.ctx 应为含 skill 记录的 JSONL: %s", ctxData)
	}
	if _, has := out["usage"]; has {
		t.Fatal("成功响应不应含 usage")
	}
	// 会话去重：第二次调用不再 bump
	loadSkillExec(t, tl, "deploy")
	usage := dbop.QueryRow(cf.DB(), `SELECT usage FROM skill WHERE scope=? AND name='deploy'`,
		filepath.Join(tmp, "proj")).Int("usage")
	if usage != 1 {
		t.Fatalf("usage 应为 1（会话去重），got %d", usage)
	}
	// 跨消息去重：同会话新工具实例（模拟下一条用户消息）仍不 bump，且 pref_skill.ctx 幂等去重
	loadSkillExec(t, newLoadSkillTool("alice", filepath.Join(tmp, "proj"), sid), "deploy")
	usage = dbop.QueryRow(cf.DB(), `SELECT usage FROM skill WHERE scope=? AND name='deploy'`,
		filepath.Join(tmp, "proj")).Int("usage")
	if usage != 1 {
		t.Fatalf("跨消息同会话 usage 应仍为 1，got %d", usage)
	}
	// 不同会话不去重：usage 再 +1
	loadSkillExec(t, newLoadSkillTool("alice", filepath.Join(tmp, "proj"), "sess-2"), "deploy")
	usage = dbop.QueryRow(cf.DB(), `SELECT usage FROM skill WHERE scope=? AND name='deploy'`,
		filepath.Join(tmp, "proj")).Int("usage")
	if usage != 2 {
		t.Fatalf("新会话 usage 应为 2，got %d", usage)
	}

	// not_found + 跨类提示：skill 查不到但 pref 有同名
	out = loadSkillExec(t, tl, "style")
	if out["error"] != "not_found" {
		t.Fatalf("应 not_found: %v", out)
	}
	if reason, _ := out["reason"].(string); reason == "" {
		t.Fatalf("应带跨类提示: %v", out)
	}

	// invalid
	out = loadSkillExec(t, tl, "")
	if out["error"] != "invalid" {
		t.Fatalf("应 invalid: %v", out)
	}
}

// TestLoadCtxChronologicalOrder 覆盖：pref 与 skill 混排时按装载动作时间序追加，
// 不分区间、不排序，保证系统提示词前缀稳定。
func TestLoadCtxChronologicalOrder(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()

	dbop.Exec(cf.DB(), `INSERT INTO pref (login, name, title, body) VALUES ('erin', 'tone', '语气', '温和')`)
	gRoot := skillsRoot()
	os.MkdirAll(filepath.Join(gRoot, "deploy"), 0755)
	os.WriteFile(filepath.Join(gRoot, "deploy", "SKILL.md"),
		[]byte("---\nname: deploy\ndescription: 部署\n---\nskill-body"), 0644)
	rebuildSkillIndex("")

	sid := "sess-order"
	loadExec(t, newLoadPrefTool("erin", sid), loadPrefArgs{Name: "tone"})
	loadSkillExec(t, newLoadSkillTool("erin", "", sid), "deploy")
	loadExec(t, newLoadPrefTool("erin", sid), loadPrefArgs{Name: "tone"}) // 重复装载：idx 追加重复行，重建时去重

	// 切换点重建：idx → ctx，按首次出现顺序、按 kind+name 去重
	if err := rebuildLoadCtx("erin", "", sid); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(loadCtxPath("erin", sid))
	if err != nil {
		t.Fatal(err)
	}
	got := string(data)
	iPref := strings.Index(got, `"name":"tone"`)
	iSkill := strings.Index(got, `"name":"deploy"`)
	if iPref < 0 || iSkill < 0 || iPref > iSkill {
		t.Fatalf("应按时间序 pref 在前、skill 在后: %s", got)
	}
	if strings.Count(got, `"name":"tone"`) != 1 {
		t.Fatalf("重复装载应幂等去重: %s", got)
	}
	// 渲染：混排正文在同一区输出
	seg := renderLoadedCtx("erin", sid)
	if !strings.Contains(seg, "## 已装载 skill / pref 正文") ||
		!strings.Contains(seg, "温和") || !strings.Contains(seg, "skill-body") {
		t.Fatalf("渲染应含区标题与两类正文: %q", seg)
	}
}

// TestLoadSkillAttachments 覆盖附件清单、读取边界及主体/附件计数与注入隔离。
func TestLoadSkillAttachments(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	dir := filepath.Join(skillsRoot(), "assets")
	if err := os.MkdirAll(filepath.Join(dir, "nested"), 0755); err != nil {
		t.Fatal(err)
	}
	for name, body := range map[string]string{
		"SKILL.md": "---\nname: assets\ndescription: 附件\n---\nmain-body",
		"z.md":     "z-body",
		"a.json":   `{"a":1}`,
		// 大小写不同的主体名与前导空格名：读取白名单会拒绝，清单必须同样不列出。
		"skill.md": "lower-body",
		" lead.md": "lead-body",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "nested", "hidden.md"), []byte("hidden"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(dir, "a.json"), filepath.Join(dir, "link.json")); err != nil {
		t.Fatal(err)
	}
	rebuildSkillIndex("")
	sid := "sess-assets"
	tl := newLoadSkillTool("alice", "", sid)

	out := loadSkillExec(t, tl, "assets")
	files, _ := out["files"].([]any)
	if len(files) != 2 || files[0] != "a.json" || files[1] != "z.md" {
		t.Fatalf("附件应排序且排除主体/目录/符号链接: %v", out)
	}
	usage := func() int64 {
		return dbop.QueryRow(cf.DB(), `SELECT usage FROM skill WHERE scope='' AND name='assets'`).Int("usage")
	}
	if usage() != 1 {
		t.Fatalf("主体装载 usage 应为 1: %d", usage())
	}
	out = loadSkillExec(t, tl, "assets", "a.json")
	if out["loaded"] != false || out["content"] != `{"a":1}` || usage() != 1 {
		t.Fatalf("附件读取不应计数: %v usage=%d", out, usage())
	}
	idxBefore, err := os.ReadFile(loadIdxPath("alice", sid))
	if err != nil {
		t.Fatal(err)
	}
	loadSkillExec(t, tl, "assets", "z.md")
	idxAfter, err := os.ReadFile(loadIdxPath("alice", sid))
	if err != nil {
		t.Fatal(err)
	}
	if string(idxBefore) != string(idxAfter) {
		t.Fatalf("附件读取不应写 idx: before=%q after=%q", idxBefore, idxAfter)
	}
	if err := rebuildLoadCtx("alice", "", sid); err != nil {
		t.Fatal(err)
	}
	ctx, err := os.ReadFile(loadCtxPath("alice", sid))
	if err != nil {
		t.Fatal(err)
	}
	var entry loadCtxEntry
	if err := json.Unmarshal(bytes.TrimSpace(ctx), &entry); err != nil {
		t.Fatal(err)
	}
	if entry.Body != "main-body" || strings.Join(entry.Files, ",") != "a.json,z.md" {
		t.Fatalf("注入应为纯正文与独立附件清单: %+v", entry)
	}
	seg := renderLoadedCtx("alice", sid)
	if !strings.Contains(seg, "main-body") || strings.Contains(seg, `\"content\"`) || !strings.Contains(seg, "附件（可用 skill_load") {
		t.Fatalf("渲染应为 Markdown 正文与附件清单: %q", seg)
	}

	for _, file := range []string{"SKILL.md", ".", "..", "../a.json", "nested/hidden.md", `nested\hidden.md`, "/a.json", "link.json", "missing.md", "skill.md", "Skill.md", " ", "a\nb.md", strings.Repeat("x", 129)} {
		out = loadSkillExec(t, tl, "assets", file)
		if out["ok"] != false || (out["error"] != "invalid" && out["error"] != "not_found") {
			t.Fatalf("file=%q 应被拒绝: %v", file, out)
		}
	}
	if usage() != 1 {
		t.Fatalf("失败附件请求不应计数: %d", usage())
	}

	os.WriteFile(filepath.Join(dir, "binary.bin"), []byte{0xff, 0xfe}, 0644)
	if out = loadSkillExec(t, tl, "assets", "binary.bin"); out["error"] != "invalid" {
		t.Fatalf("二进制应拒绝: %v", out)
	}
	// 含 NUL 的合法 UTF-8 同样应判为二进制。
	os.WriteFile(filepath.Join(dir, "nul.txt"), []byte("a\x00b"), 0644)
	if out = loadSkillExec(t, tl, "assets", "nul.txt"); out["error"] != "invalid" {
		t.Fatalf("含 NUL 应拒绝: %v", out)
	}
	os.WriteFile(filepath.Join(dir, "large.txt"), bytes.Repeat([]byte("a"), maxAttachmentBytes+10), 0644)
	out = loadSkillExec(t, tl, "assets", "large.txt")
	if out["truncated"] != true || out["size"] != float64(maxAttachmentBytes+10) || len(out["content"].(string)) != maxAttachmentBytes {
		t.Fatalf("超大附件应截断: %v", out)
	}
	for i := range maxAttachments {
		os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d", i)), []byte("x"), 0644)
	}
	// 合格附件数超过 maxAttachments（5 + maxAttachments）时必须硬报错，不截断、不隐瞒。
	out = loadSkillExec(t, tl, "assets")
	if out["ok"] != false || out["error"] != "invalid" ||
		!strings.Contains(fmt.Sprint(out["reason"]), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("超限应硬报错并写明上限 %d: %v", maxAttachments, out)
	}
}

// TestLoadCtxFilesOverLimit 覆盖：附件超过 maxAttachments 时装载硬报错（invalid，
// 原因写明上限且不写 idx）；rebuildLoadCtx 按单 skill 失败隔离跳过该 skill（不写 ctx 条目）。
func TestLoadCtxFilesOverLimit(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12995, tmp)
	register()
	dir := filepath.Join(skillsRoot(), "many")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"),
		[]byte("---\nname: many\ndescription: 多附件\n---\nmain-body"), 0644); err != nil {
		t.Fatal(err)
	}
	for i := range maxAttachments + 1 {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("f%03d.txt", i)), []byte("x"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	rebuildSkillIndex("")
	sid := "sess-many"
	out := loadSkillExec(t, newLoadSkillTool("bob", "", sid), "many")
	if out["ok"] != false || out["error"] != "invalid" ||
		!strings.Contains(fmt.Sprint(out["reason"]), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("附件超限应硬报错并写明上限 %d: %v", maxAttachments, out)
	}
	if _, err := os.Stat(loadIdxPath("bob", sid)); !os.IsNotExist(err) {
		t.Fatalf("装载失败不应写 idx: err=%v", err)
	}
	if err := appendIdxEntry("bob", sid, "skill", "many"); err != nil {
		t.Fatal(err)
	}
	if err := rebuildLoadCtx("bob", "", sid); err != nil {
		t.Fatal(err)
	}
	ctx, err := os.ReadFile(loadCtxPath("bob", sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(string(ctx)) != "" {
		t.Fatalf("超限 skill 不应写进 ctx: %q", ctx)
	}
}

// TestLoadSkillFilesReadErrorIsolation 覆盖评审建议 1：附件清单读取遇到非“超限”错误
// （此处用目录读权限缺失触发 EACCES：SKILL.md 仍可按名读取，os.ReadDir 失败）时，
// skill_load 返回 internal（不误报 invalid、不写 idx），rebuildLoadCtx 只跳过该 skill
// （不写 ctx 条目），其余 skill 照常重建。
func TestLoadSkillFilesReadErrorIsolation(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 绕过目录读权限，无法模拟附件清单读取失败（仅在非 root 下验证）")
	}
	tmp := t.TempDir()
	loadConfig(12994, tmp)
	register()

	gRoot := skillsRoot()
	for _, name := range []string{"locked", "healthy"} {
		dir := filepath.Join(gRoot, name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"),
			[]byte("---\nname: "+name+"\ndescription: d\n---\n"+name+"-body"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	rebuildSkillIndex("")
	locked := filepath.Join(gRoot, "locked")
	if err := os.Chmod(locked, 0o111); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(locked, 0o755)

	sid := "sess-readerr"
	out := loadSkillExec(t, newLoadSkillTool("carol", "", sid), "locked")
	if out["ok"] != false || out["error"] != "internal" {
		t.Fatalf("非超限读错应返回 internal: %v", out)
	}
	if _, err := os.Stat(loadIdxPath("carol", sid)); !os.IsNotExist(err) {
		t.Fatalf("装载失败不应写 idx: err=%v", err)
	}
	for _, name := range []string{"locked", "healthy"} {
		if err := appendIdxEntry("carol", sid, "skill", name); err != nil {
			t.Fatal(err)
		}
	}
	if err := rebuildLoadCtx("carol", "", sid); err != nil {
		t.Fatal(err)
	}
	ctx, err := os.ReadFile(loadCtxPath("carol", sid))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(ctx), `"name":"locked"`) {
		t.Fatalf("读取失败的 skill 不应写进 ctx: %s", ctx)
	}
	if !strings.Contains(string(ctx), `"name":"healthy"`) || !strings.Contains(string(ctx), "healthy-body") {
		t.Fatalf("其余 skill 应照常重建: %s", ctx)
	}
}
