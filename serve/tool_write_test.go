package serve

import (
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

// execTool 执行工具并解析响应 JSON。
func execTool(t *testing.T, tl *tool.Tool, args map[string]any) map[string]any {
	t.Helper()
	raw, _ := json.Marshal(args)
	parts, err := tl.Exec(context.Background(), string(raw))
	if err != nil {
		t.Fatalf("exec: %v", err)
	}
	if len(parts) == 0 {
		t.Fatal("无响应")
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(parts[0].Text), &out); err != nil {
		t.Fatalf("解码: %v\n%s", err, parts[0].Text)
	}
	return out
}

// execAction 在 args 上补 action 后执行，供 manage_* 工具按分支调用。
func execAction(t *testing.T, tl *tool.Tool, action string, args map[string]any) map[string]any {
	t.Helper()
	args["action"] = action
	return execTool(t, tl, args)
}

// seedWriteUsers 造 admin / alice / bob 三个用户，供写侧工具的授权与隔离断言使用。
func seedWriteUsers(t *testing.T) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"admin", "x", 1, "Admin")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", "x", 0, "Alice")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"bob", "x", 0, "Bob")
}

// TestWriteTools 联调：skill_manage / pref_manage 的 save/delete/list 三个 action。
func TestWriteTools(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()
	seedWriteUsers(t)

	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0755)

	mg := newManageSkillTool(workdir, "admin", false)

	// ---------- skill_manage save ----------
	out := execAction(t, mg, "save", map[string]any{
		"name": "my-skill", "description": "我的技能", "body": "第一版正文", "scope": "project",
	})
	if out["ok"] != true || out["name"] != "my-skill" || out["description"] != "我的技能" {
		t.Fatalf("save 响应异常: %v", out)
	}
	md := filepath.Join(workdir, ".botany", "skills", "my-skill", "SKILL.md")
	raw, err := os.ReadFile(md)
	if err != nil {
		t.Fatalf("SKILL.md 应落盘在项目分区: %v", err)
	}
	if !strings.Contains(string(raw), "第一版正文") || !strings.Contains(string(raw), "name: my-skill") {
		t.Fatalf("SKILL.md 内容异常:\n%s", raw)
	}
	if it := getSkillIn(workdir, "my-skill"); it == nil {
		t.Fatal("索引应含 my-skill")
	}
	// 全局分区不应被写入
	if it := getSkillIn("", "my-skill"); it != nil {
		t.Fatal("save 不应写全局分区")
	}

	// scope=global 写入全局分区
	out = execAction(t, mg, "save", map[string]any{
		"name": "my-skill", "description": "全局版", "body": "全局正文", "scope": "global",
	})
	if out["ok"] != true {
		t.Fatalf("scope=global 写入应成功: %v", out)
	}
	if it := getSkillIn("", "my-skill"); it == nil || it.Description != "全局版" {
		t.Fatalf("全局分区应含 my-skill: %+v", it)
	}
	// 非法 scope 报 invalid
	out = execAction(t, mg, "save", map[string]any{"name": "bad-scope", "description": "d", "body": "b", "scope": "nope"})
	if out["error"] != "invalid" {
		t.Fatalf("非法 scope 应 invalid: %v", out)
	}

	// 覆盖正文
	out = execAction(t, mg, "save", map[string]any{
		"name": "my-skill", "description": "我的技能v2", "body": "第二版正文", "scope": "project",
	})
	if out["ok"] != true {
		t.Fatalf("覆盖应成功: %v", out)
	}
	raw, _ = os.ReadFile(md)
	if !strings.Contains(string(raw), "第二版正文") || strings.Contains(string(raw), "第一版正文") {
		t.Fatalf("覆盖后正文异常:\n%s", raw)
	}
	if it := getSkillIn(workdir, "my-skill"); it == nil || it.Description != "我的技能v2" {
		t.Fatalf("索引 description 应已刷新: %+v", it)
	}

	// 非法名称 / 超长描述 / 缺参数
	for _, c := range []map[string]any{
		{"name": "Bad_Name!", "description": "x", "body": "b", "scope": "project"},
		{"name": "", "description": "x", "body": "b", "scope": "project"},
		{"name": "ok-name", "description": strings.Repeat("长", 201), "body": "b", "scope": "project"},
		{"name": strings.Repeat("a", 65), "description": "x", "body": "b", "scope": "project"},
		{"description": "缺 name", "body": "b", "scope": "project"},
		{"name": "no-desc", "body": "b", "scope": "project"},
		{"name": "no-scope", "description": "x", "body": "b"},
	} {
		out = execAction(t, mg, "save", c)
		if out["error"] != "invalid" {
			t.Fatalf("save 应 invalid: %v -> %v", c, out)
		}
	}

	// 配额：造满 200 条后第 201 条报错
	for i := range 199 {
		if err := saveSkillIn(workdir, sprintf("q-%03d", i), "d", "b"); err != nil {
			t.Fatalf("造数 #%d: %v", i, err)
		}
	}
	out = execAction(t, mg, "save", map[string]any{"name": "over-quota", "description": "d", "body": "b", "scope": "project"})
	if out["error"] != "invalid" || !strings.Contains(strOf(out["reason"]), "上限") {
		t.Fatalf("超配额应报错: %v", out)
	}
	// 更新既有条目不受配额限制
	out = execAction(t, mg, "save", map[string]any{"name": "my-skill", "description": "d", "body": "b", "scope": "project"})
	if out["ok"] != true {
		t.Fatalf("更新既有条目不应受配额限制: %v", out)
	}
	// ---------- skill_manage delete ----------
	out = execAction(t, mg, "delete", map[string]any{"name": "not-exist", "scope": "project"})
	if out["error"] != "not_found" {
		t.Fatalf("删除不存在应 not_found: %v", out)
	}
	// 缺 scope 报 invalid（必填，不依赖默认值）
	if out := execAction(t, mg, "delete", map[string]any{"name": "no-scope-del"}); out["error"] != "invalid" {
		t.Fatalf("delete 缺 scope 应 invalid: %v", out)
	}
	// 全局同名条目：项目分区没有，应 not_found 且带跨分区提示
	gRoot := skillsRoot()
	os.MkdirAll(filepath.Join(gRoot, "global-only"), 0755)
	os.WriteFile(filepath.Join(gRoot, "global-only", "SKILL.md"),
		[]byte("---\nname: global-only\ndescription: 全局\n---\ng"), 0644)
	rebuildSkillIndex("")
	out = execAction(t, mg, "delete", map[string]any{"name": "global-only", "scope": "project"})
	if out["error"] != "not_found" || !strings.Contains(strOf(out["reason"]), "scope=global") {
		t.Fatalf("删除全局条目应 not_found 并提示改用 scope=global: %v", out)
	}
	// 改用 scope=global 删除全局条目
	out = execAction(t, mg, "delete", map[string]any{"name": "global-only", "scope": "global"})
	if out["ok"] != true {
		t.Fatalf("scope=global 删除应成功: %v", out)
	}
	if _, err := os.Stat(filepath.Join(gRoot, "global-only")); !os.IsNotExist(err) {
		t.Fatalf("全局目录应已删除: %v", err)
	}
	// 删项目条目：连目录一起删
	out = execAction(t, mg, "delete", map[string]any{"name": "my-skill", "scope": "project"})
	if out["ok"] != true {
		t.Fatalf("删除应成功: %v", out)
	}
	if _, err := os.Stat(md); !os.IsNotExist(err) {
		t.Fatalf("目录应已删除: %v", err)
	}
	// 全局同名条目仍在（合并视图会把它入项目索引），先删掉再断言索引清除
	out = execAction(t, mg, "delete", map[string]any{"name": "my-skill", "scope": "global"})
	if out["ok"] != true {
		t.Fatalf("删除全局条目应成功: %v", out)
	}
	// scope=global 删除只重建全局索引，项目索引惰性重建
	rebuildSkillIndex(workdir)
	if it := getSkillIn(workdir, "my-skill"); it != nil {
		t.Fatal("索引应已清除")
	}

	// ---------- skill_manage list ----------
	// 清出配额空间：删掉部分造数条目
	for i := range 10 {
		if err := deleteSkillIn(workdir, sprintf("q-%03d", i)); err != nil {
			t.Fatal(err)
		}
	}
	// 项目分区放两条、全局分区放一条，验证 scope 标注、排序与不含正文
	if err := saveSkillIn(workdir, "a-proj", "项目甲", "b"); err != nil {
		t.Fatal(err)
	}
	if err := saveSkillIn(workdir, "b-proj", "项目乙", "b"); err != nil {
		t.Fatal(err)
	}
	if err := saveSkillIn("", "g-skill", "全局技能", "secret-body"); err != nil {
		t.Fatal(err)
	}
	// 其他项目的条目不得出现在 list 结果中
	otherDir := filepath.Join(tmp, "other-proj")
	os.MkdirAll(otherDir, 0755)
	if err := saveSkillIn(otherDir, "other-skill", "他项目技能", "b"); err != nil {
		t.Fatal(err)
	}
	out = execAction(t, mg, "list", map[string]any{})
	if out["ok"] != true {
		t.Fatalf("list 应成功: %v", out)
	}
	items, _ := out["skills"].([]any)
	if len(items) < 3 {
		t.Fatalf("list 应含项目+全局条目: %v", out)
	}
	sawProj, sawGlobal := 0, 0
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["body"] != nil {
			t.Fatalf("list 不应返回正文: %v", m)
		}
		if m["name"] == nil || m["description"] == nil || m["usage"] == nil {
			t.Fatalf("list 条目缺 name/description/usage: %v", m)
		}
		if m["name"] == "other-skill" {
			t.Fatalf("list 不应含其他项目的条目: %v", m)
		}
		switch m["scope"] {
		case "project":
			sawProj++
		case "global":
			sawGlobal++
			if m["name"] != "g-skill" {
				t.Fatalf("global 条目异常: %v", m)
			}
		default:
			t.Fatalf("scope 应为 project/global: %v", m)
		}
	}
	if sawProj < 2 || sawGlobal < 1 {
		t.Fatalf("list 覆盖不足: proj=%d global=%d", sawProj, sawGlobal)
	}
	// list 无需 admin
	if out := execAction(t, newManageSkillTool(workdir, "alice", false), "list", map[string]any{}); out["ok"] != true {
		t.Fatalf("非 admin 也应可 list: %v", out)
	}

	// ---------- pref_manage save / delete / list ----------
	mp := newManagePrefTool("alice")
	out = execAction(t, mp, "save", map[string]any{"name": "my-pref", "title": "旧标题", "body": "偏好正文"})
	if out["ok"] != true || out["name"] != "my-pref" {
		t.Fatalf("pref save 响应异常: %v", out)
	}
	it := getPref("alice", "my-pref")
	if it == nil || it.Body != "偏好正文" || it.Title != "旧标题" {
		t.Fatalf("pref 落库异常: %+v", it)
	}
	// title 随保存更新
	execAction(t, mp, "save", map[string]any{"name": "my-pref", "title": "新标题", "body": "偏好正文v2"})
	it = getPref("alice", "my-pref")
	if it == nil || it.Title != "新标题" || it.Body != "偏好正文v2" {
		t.Fatalf("pref upsert 异常: %+v", it)
	}
	// 按 login 隔离
	if getPref("bob", "my-pref") != nil {
		t.Fatal("pref 应按 login 隔离")
	}
	// 非法入参 / 缺参数
	for _, c := range []map[string]any{
		{"name": "Bad_Name!", "title": "x", "body": "b"},
		{"name": "", "title": "x", "body": "b"},
		{"name": "ok", "title": strings.Repeat("长", 201), "body": "b"},
		{"title": "缺 name", "body": "b"},
		{"name": "no-title", "body": "b"},
	} {
		out = execAction(t, mp, "save", c)
		if out["error"] != "invalid" {
			t.Fatalf("pref save 应 invalid: %v -> %v", c, out)
		}
	}
	// 配额
	for i := range 199 {
		if err := savePref("alice", sprintf("p-%03d", i), "t", "b"); err != nil {
			t.Fatalf("造数 #%d: %v", i, err)
		}
	}
	out = execAction(t, mp, "save", map[string]any{"name": "over-quota", "title": "t", "body": "b"})
	if out["error"] != "invalid" || !strings.Contains(strOf(out["reason"]), "上限") {
		t.Fatalf("pref 超配额应报错: %v", out)
	}

	// pref delete
	out = execAction(t, mp, "delete", map[string]any{"name": "not-exist", "scope": "project"})
	if out["error"] != "not_found" {
		t.Fatalf("删除不存在应 not_found: %v", out)
	}
	// 缺 scope 报 invalid（必填，不依赖默认值）
	if out := execAction(t, mg, "delete", map[string]any{"name": "no-scope-del"}); out["error"] != "invalid" {
		t.Fatalf("delete 缺 scope 应 invalid: %v", out)
	}
	out = execAction(t, mp, "delete", map[string]any{"name": "my-pref"})
	if out["ok"] != true {
		t.Fatalf("删除应成功: %v", out)
	}
	if getPref("alice", "my-pref") != nil {
		t.Fatal("pref 应已删除")
	}
	// 别人的 pref 删不到
	if err := savePref("bob", "bob-pref", "t", "b"); err != nil {
		t.Fatal(err)
	}
	out = execAction(t, mp, "delete", map[string]any{"name": "bob-pref"})
	if out["error"] != "not_found" {
		t.Fatalf("不应删掉别人的 pref: %v", out)
	}
	if getPref("bob", "bob-pref") == nil {
		t.Fatal("bob 的 pref 不应被删")
	}

	// pref list：只列本人条目，不含正文
	out = execAction(t, mp, "list", map[string]any{})
	if out["ok"] != true {
		t.Fatalf("pref list 应成功: %v", out)
	}
	items, _ = out["prefs"].([]any)
	if len(items) != 199 {
		t.Fatalf("pref list 应只含 alice 的 199 条: %d", len(items))
	}
	for _, it := range items {
		m, _ := it.(map[string]any)
		if m["body"] != nil {
			t.Fatalf("pref list 不应返回正文: %v", m)
		}
		if m["name"] == nil || m["title"] == nil {
			t.Fatalf("pref list 条目缺 name/title: %v", m)
		}
	}
	// bob 的 list 不含 alice 的条目
	out = execAction(t, newManagePrefTool("bob"), "list", map[string]any{})
	items, _ = out["prefs"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "bob-pref" {
		t.Fatalf("bob 的 list 应只含 bob-pref: %v", out)
	}
}

func sprintf(f string, a ...any) string { return fmt.Sprintf(f, a...) }

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// TestWriteToolsNonAdmin 验证非 admin 会话的写侧边界：
// skill_manage 的项目分区人人可管理（save/delete 照常可用），
// 全局分区仅 admin；pref_manage 本就是 requireSelfOrAdmin 语义，绑定 login 后只够得着本人。
func TestWriteToolsNonAdmin(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	seedWriteUsers(t)

	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0755)

	// 非 admin 的项目分区写侧放行（人人可管理项目级 skill）
	mg := newManageSkillTool(workdir, "alice", false)
	out := execAction(t, mg, "save", map[string]any{"name": "alice-skill", "description": "d", "body": "b", "scope": "project"})
	if out["ok"] != true {
		t.Fatalf("非 admin 存项目分区 skill 应成功: %v", out)
	}
	if it := getSkillIn(workdir, "alice-skill"); it == nil {
		t.Fatal("项目分区保存后应可查到")
	}
	// 全局分区仍仅 admin
	for _, action := range []string{"save", "delete"} {
		out := execAction(t, mg, action, map[string]any{"name": "alice-skill", "description": "d", "body": "b", "scope": "global"})
		if out["error"] != "forbidden" {
			t.Fatalf("非 admin 的全局 skill_manage %s 应 forbidden: %v", action, out)
		}
	}
	// 用户不存在同样按非 admin 处理（全局分区被拒）
	if out := execAction(t, newManageSkillTool(workdir, "ghost", false), "save",
		map[string]any{"name": "x", "description": "d", "body": "b", "scope": "global"}); out["error"] != "forbidden" {
		t.Fatalf("不存在的用户写全局分区应 forbidden: %v", out)
	}

	// pref 写侧按 login 隔离：同名条目互不覆盖，也落不到全局行
	execAction(t, newManagePrefTool("alice"), "save", map[string]any{"name": "shared", "title": "爱丽丝版", "body": "A"})
	execAction(t, newManagePrefTool("bob"), "save", map[string]any{"name": "shared", "title": "鲍勃版", "body": "B"})
	if it := getPref("alice", "shared"); it == nil || it.Title != "爱丽丝版" || it.Body != "A" {
		t.Fatalf("alice 的 pref 被污染: %+v", it)
	}
	if it := getPref("bob", "shared"); it == nil || it.Title != "鲍勃版" || it.Body != "B" {
		t.Fatalf("bob 的 pref 被污染: %+v", it)
	}
	if it := getPref("", "shared"); it != nil {
		t.Fatal("pref save 不应写全局行（login=''）")
	}

	// alice 的删除工具只删得掉自己的条目
	out = execAction(t, newManagePrefTool("alice"), "delete", map[string]any{"name": "shared"})
	if out["ok"] != true {
		t.Fatalf("删除自己的 pref 应成功: %v", out)
	}
	if getPref("bob", "shared") == nil {
		t.Fatal("bob 的 pref 不应被 alice 删掉")
	}

	// admin 的 skill 删除工具只作用于本项目分区
	if err := saveSkillIn(workdir, "alice-skill", "d", "b"); err != nil {
		t.Fatal(err)
	}
	other := filepath.Join(tmp, "other")
	os.MkdirAll(other, 0755)
	if err := saveSkillIn(other, "alice-skill", "d", "b"); err != nil {
		t.Fatal(err)
	}
	out = execAction(t, newManageSkillTool(workdir, "admin", false), "delete", map[string]any{"name": "alice-skill", "scope": "project"})
	if out["ok"] != true {
		t.Fatalf("删除本项目 skill 应成功: %v", out)
	}
	if getSkillIn(other, "alice-skill") == nil {
		t.Fatal("其他项目分区的同名 skill 不应被删")
	}
}

// TestWriteToolSchema 锁定写侧工具的入参面：身份只在构造期注入，
// schema 里不出现 login / sid / uid / rank / mode；action 必填且为严格枚举；
// scope 仅 skill_manage 暴露（分区选择）。
func TestWriteToolSchema(t *testing.T) {
	for _, c := range []struct {
		tl      *tool.Tool
		want    []string
		wantReq []string
	}{
		{newManageSkillTool("/nonexistent", "admin", false),
			[]string{"action", "name", "description", "body", "scope", "from", "attachments", "files"}, []string{"action"}},
		{newManagePrefTool("alice"),
			[]string{"action", "name", "title", "body", "path"}, []string{"action"}},
	} {
		raw, err := json.Marshal(c.tl)
		if err != nil {
			t.Fatal(err)
		}
		var spec struct {
			Function struct {
				Name       string `json:"name"`
				Parameters struct {
					Properties map[string]any `json:"properties"`
					Required   []string       `json:"required"`
				} `json:"parameters"`
			} `json:"function"`
		}
		if err := json.Unmarshal(raw, &spec); err != nil {
			t.Fatalf("%s 解码 schema 失败: %v", c.tl.Name(), err)
		}
		props := spec.Function.Parameters.Properties
		if len(props) != len(c.want) {
			t.Fatalf("%s 参数应为 %v，got %v", spec.Function.Name, c.want, props)
		}
		for _, k := range c.want {
			if _, has := props[k]; !has {
				t.Fatalf("%s 缺参数 %s", spec.Function.Name, k)
			}
		}
		for k := range props {
			switch k {
			case "login", "sid", "uid", "rank", "mode":
				t.Fatalf("%s 不应暴露参数 %s（身份只能构造期注入）", spec.Function.Name, k)
			case "scope":
				if spec.Function.Name != "skill_manage" {
					t.Fatalf("%s 不应暴露参数 scope", spec.Function.Name)
				}
			}
		}
		if len(spec.Function.Parameters.Required) != len(c.wantReq) {
			t.Fatalf("%s required 应为 %v，got %v", spec.Function.Name, c.wantReq, spec.Function.Parameters.Required)
		}
		// action 必须是严格枚举
		act, _ := props["action"].(map[string]any)
		enum, _ := act["enum"].([]any)
		if len(enum) != 4 {
			t.Fatalf("%s action 应为 save/delete/list/import 四值枚举: %v", spec.Function.Name, act)
		}
	}
}

// TestManageSkillImplicitWorkdir 验证隐式临时 workdir（未绑定项目目录）下
// skill_manage：项目分区 save/delete 拒绝（forbidden）且无副作用；
// 全局分区 save/delete/import 仅 admin 放行，非 admin 仍 forbidden；
// list 放行且只列全局分区；list 忽略 scope；import 不接受 scope（携带即 invalid）。
func TestManageSkillImplicitWorkdir(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	seedWriteUsers(t)
	mg := newManageSkillTool("/tmp/implicit-workdir", "admin", true)

	// 项目分区 save/delete 应 forbidden，且无副作用
	for _, action := range []string{"save", "delete"} {
		out := execAction(t, mg, action, map[string]any{
			"name": "x", "description": "d", "body": "b", "scope": "project",
		})
		if out["error"] != "forbidden" {
			t.Fatalf("implicit workdir 下项目分区 %s 应 forbidden: %v", action, out)
		}
	}
	if it := getSkillIn("/tmp/implicit-workdir", "x"); it != nil {
		t.Fatal("implicit workdir 下项目分区 save 不应写入 skill")
	}

	// admin 下全局分区 save 放行，且确实写入全局分区（不落项目分区）
	out := execAction(t, mg, "save", map[string]any{
		"name": "g-implicit", "description": "全局版", "body": "全局正文", "scope": "global",
	})
	if out["ok"] != true {
		t.Fatalf("implicit workdir 下 admin 全局 save 应放行: %v", out)
	}
	if it := getSkillIn("", "g-implicit"); it == nil || it.Description != "全局版" {
		t.Fatalf("全局分区应含 g-implicit: %+v", it)
	}
	if it := getSkillIn("/tmp/implicit-workdir", "g-implicit"); it != nil {
		t.Fatal("全局 save 不应写入项目分区")
	}

	// admin 下 import 放行（import 一律视为全局分区）
	src := filepath.Join(tmp, "import-src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "SKILL.md"),
		[]byte("---\nname: imp-implicit\ndescription: 导入版\n---\nbody"), 0o644)
	out = execAction(t, mg, "import", map[string]any{"name": "imp-implicit", "from": src})
	if out["ok"] != true {
		t.Fatalf("implicit workdir 下 admin import 应放行: %v", out)
	}
	if it := getSkillIn("", "imp-implicit"); it == nil {
		t.Fatal("import 后全局索引应含 imp-implicit")
	}

	// admin 下全局分区 delete 放行，且确实删除全局条目
	out = execAction(t, mg, "delete", map[string]any{"name": "imp-implicit", "scope": "global"})
	if out["ok"] != true {
		t.Fatalf("implicit workdir 下 admin 全局 delete 应放行: %v", out)
	}
	if it := getSkillIn("", "imp-implicit"); it != nil {
		t.Fatal("全局分区的 imp-implicit 应已删除")
	}

	// 非 admin 下全局分区 save/delete/import 仍 forbidden
	nonAdmin := newManageSkillTool("/tmp/implicit-workdir", "alice", true)
	for _, c := range []struct {
		action string
		args   map[string]any
	}{
		{"save", map[string]any{"name": "g-alice", "description": "d", "body": "b", "scope": "global"}},
		{"delete", map[string]any{"name": "g-implicit", "scope": "global"}},
		{"import", map[string]any{"name": "imp-implicit", "from": src}},
	} {
		out := execAction(t, nonAdmin, c.action, c.args)
		if out["error"] != "forbidden" {
			t.Fatalf("非 admin 在 implicit workdir 下全局 %s 应 forbidden: %v", c.action, out)
		}
	}
	if it := getSkillIn("", "g-alice"); it != nil {
		t.Fatal("非 admin 全局 save 不应写入")
	}
	if it := getSkillIn("", "g-implicit"); it == nil {
		t.Fatal("非 admin 全局 delete 不应删除既有条目")
	}

	// list 放行：只列全局分区，不含任何项目分区条目
	out = execAction(t, mg, "list", map[string]any{})
	if out["ok"] != true {
		t.Fatalf("implicit workdir 下 list 应放行: %v", out)
	}
	skills, _ := out["skills"].([]any)
	if len(skills) == 0 {
		t.Fatalf("implicit workdir 下 list 应含全局分区条目: %v", out)
	}
	for _, raw := range skills {
		s, _ := raw.(map[string]any)
		if s["scope"] != "global" {
			t.Fatalf("implicit workdir 下 list 只应含全局分区条目: %v", s)
		}
	}

	// list 忽略 scope：携带 scope=project 仍放行
	out = execAction(t, mg, "list", map[string]any{"scope": "project"})
	if out["ok"] != true {
		t.Fatalf("implicit workdir 下 list 应忽略 scope 并放行: %v", out)
	}

	// import 携带 scope=project 返回 invalid（而非 forbidden），且无副作用
	out = execAction(t, mg, "import", map[string]any{"name": "imp-scope", "from": src, "scope": "project"})
	if out["error"] != "invalid" {
		t.Fatalf("implicit workdir 下 import 携带 scope 应 invalid: %v", out)
	}
	if it := getSkillIn("", "imp-scope"); it != nil {
		t.Fatal("import 携带 scope 不应写入全局分区")
	}
}

func TestManageActionInvalid(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12995, tmp)
	register()
	seedWriteUsers(t)
	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0755)

	for _, tl := range []struct {
		name string
		tl   *tool.Tool
	}{
		{"skill_manage", newManageSkillTool(workdir, "admin", false)},
		{"pref_manage", newManagePrefTool("admin")},
	} {
		for _, action := range []string{"update", "SAVE", ""} {
			out := execAction(t, tl.tl, action, map[string]any{"name": "x", "description": "d", "body": "b"})
			if out["error"] != "invalid" {
				t.Fatalf("%s 非法 action %q 应 invalid: %v", tl.name, action, out)
			}
		}
	}
	// 非法 action 不应产生任何副作用
	if it := getSkillIn(workdir, "x"); it != nil {
		t.Fatal("非法 action 不应写入 skill")
	}
	if it := getPref("admin", "x"); it != nil {
		t.Fatal("非法 action 不应写入 pref")
	}
}

// TestSetupToolboxSkillManageImplicit 验证 setupToolbox 对隐式临时 workdir 的判定与接线：
// home 等于 <workDir>/users/<login>/<sid>/workdir 时视为未绑定项目目录，
// skill_manage 的项目分区拒绝、全局分区放行；绑定真实项目目录时项目分区放行。
func TestSetupToolboxSkillManageImplicit(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12994, tmp)
	register()
	initTasksDB()
	t.Cleanup(func() { tasksStore = nil })
	seedWriteUsers(t)

	const login = "admin"
	uid := dbop.QueryRow(cf.DB(), "SELECT id FROM users WHERE login=?", login).Uint("id")
	loginCache.Store(uid, login)

	const sidImplicit = "0190d5d0-1234-7000-8000-im0000000001"
	const sidBound = "0190d5d0-1234-7000-8000-im0000000002"
	implicitHome := filepath.Join(userDataDir(login), sidImplicit, "workdir")
	boundHome := filepath.Join(tmp, "bound-project")
	for _, p := range []string{implicitHome, boundHome} {
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, s := range []struct{ sid, home string }{
		{sidImplicit, implicitHome},
		{sidBound, boundHome},
	} {
		dbop.Exec(cf.DB(), `INSERT INTO sessions (id, user_id, title) VALUES (?, ?, ?)`, s.sid, uid, "implicit-skill")
		dbop.Exec(cf.DB(), `INSERT INTO session_paths (session_id,path,writable,is_home) VALUES (?,?,1,1)`, s.sid, s.home)
	}

	boxImplicit, err := setupToolbox(loadSessionPaths(cf.DB(), uid, sidImplicit), taskAccumStub{}, login, sidImplicit)
	if err != nil {
		t.Fatalf("setupToolbox(implicit): %v", err)
	}
	mgImplicit := findTool(boxImplicit, "skill_manage")
	if mgImplicit == nil {
		t.Fatal("toolbox 中缺少 skill_manage 工具")
	}
	if out := execAction(t, mgImplicit, "save", map[string]any{
		"name": "imp-proj", "description": "d", "body": "b", "scope": "project",
	}); out["error"] != "forbidden" {
		t.Fatalf("隐式 home 下项目分区 save 应 forbidden: %v", out)
	}
	if out := execAction(t, mgImplicit, "save", map[string]any{
		"name": "imp-glob", "description": "全局版", "body": "b", "scope": "global",
	}); out["ok"] != true {
		t.Fatalf("隐式 home 下 admin 全局 save 应放行: %v", out)
	}

	boxBound, err := setupToolbox(loadSessionPaths(cf.DB(), uid, sidBound), taskAccumStub{}, login, sidBound)
	if err != nil {
		t.Fatalf("setupToolbox(bound): %v", err)
	}
	mgBound := findTool(boxBound, "skill_manage")
	if mgBound == nil {
		t.Fatal("toolbox 中缺少 skill_manage 工具")
	}
	if out := execAction(t, mgBound, "save", map[string]any{
		"name": "bound-proj", "description": "d", "body": "b", "scope": "project",
	}); out["ok"] != true {
		t.Fatalf("绑定项目目录后项目分区 save 应放行: %v", out)
	}
}
