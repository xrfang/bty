package serve

import (
	"os"
	"path/filepath"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// TestPrefImport 联调验证：prefs 源目录导入与全局行合并视图。
// 覆盖：frontmatter 解析、import 落区（admin→login=”，普通用户→本人）、
// 全局行对所有人可见、本人/admin 行优先、墓碑压制全局行、目录名≠name 按 name 导入。
func TestPrefImport(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12998, tmp)

	// 造源目录：g-a 正常；g-b 目录名≠name（按 frontmatter name 导入）；g-c 无 title（跳过）
	mk := func(dir, content string) {
		d := filepath.Join(prefsRoot(), dir)
		os.MkdirAll(d, 0755)
		os.WriteFile(filepath.Join(d, "PREF.md"), []byte(content), 0644)
	}
	mk("g-a", "---\nname: g-a\ntitle: 全局甲的触发条件\ndescription: 全局甲的触发条件\n---\n\n# 全局甲\n\n正文甲\n")
	mk("g-b", "---\nname: wrong-name\ntitle: 名字不一致\n---\n\n正文\n")
	mk("g-c", "---\nname: g-c\n---\n\n正文\n")

	files := scanPrefFiles(prefsRoot())
	if len(files) != 2 || files[0].Name != "g-a" || files[0].Title != "全局甲的触发条件" || files[1].Name != "wrong-name" {
		t.Fatalf("scanPrefFiles 结果错误: %+v", files)
	}

	// admin 导入：落 login='' 全局行
	imported := importPrefFiles("", prefsRoot())
	if len(imported) != 2 || imported[0]["name"] != "g-a" || imported[0]["overwritten"] != false {
		t.Fatalf("importPrefFiles 结果错误: %v", imported)
	}
	if r := dbop.QueryRow(cf.DB(), `SELECT title FROM pref WHERE login='' AND name='wrong-name'`); r == nil {
		t.Fatalf("目录名≠name 应按 frontmatter name 落行")
	}
	if r := dbop.QueryRow(cf.DB(), `SELECT title FROM pref WHERE login='' AND name='g-a'`); r == nil {
		t.Fatalf("全局行未落 login=''")
	} else if r.Str("title") != "全局甲的触发条件" {
		t.Fatalf("全局行 title 错误: %q", r.Str("title"))
	}

	// 任意 login（含未注册用户）都能看到全局行
	items := listPrefs("nobody")
	if len(items) != 2 || items[0].Name != "g-a" || items[0].Source != "shared" {
		t.Fatalf("任意 login 都应看到全局行: %v", items)
	}

	// 普通用户导入：落本人区域，不出现在他人视图
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('alice','x',0,'Alice')`)
	imported = importPrefFiles("alice", prefsRoot())
	if len(imported) != 2 || imported[0]["overwritten"] != false {
		t.Fatalf("普通用户导入结果错误: %v", imported)
	}
	if r := dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref WHERE login='alice' AND name='g-a'`); r == nil {
		t.Fatalf("普通用户导入应落本人区域")
	}
	if r := dbop.QueryRow(cf.DB(), `SELECT 1 FROM pref WHERE login='alice' AND name='wrong-name'`); r == nil {
		t.Fatalf("普通用户导入应按 frontmatter name 落本人区域")
	}
	if items := listPrefs("boss-not-exist"); len(items) != 2 {
		t.Fatalf("他人视图不应含 alice 私有行: %v", items)
	}

	// admin 用户：admin 保存同名 pref 经 prefScope 落全局行，直接覆盖出厂版
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('boss','x',1,'Boss')`)
	if err := savePref(prefScope("boss"), "g-a", "管理员版标题", "管理员版正文"); err != nil {
		t.Fatalf("admin 保存失败: %v", err)
	}
	items = listPrefs("boss")
	if len(items) != 2 || items[0].Title != "管理员版标题" || items[0].Source != "private" {
		t.Fatalf("覆盖后的全局行应在 admin 视图中优先: %v", items)
	}

	// getPrefMerged 优先级：本人行 > 全局行（admin 覆盖后的全局行对所有人生效）
	it, owner := getPrefMerged("alice", "g-a")
	if it == nil || it.Title != "全局甲的触发条件" || owner != "alice" {
		t.Fatalf("应命中 alice 本人行: %+v owner=%q", it, owner)
	}
	it, owner = getPrefMerged("nobody", "g-a")
	if it == nil || it.Title != "管理员版标题" || owner != "" {
		t.Fatalf("应命中 admin 覆盖后的全局行 owner='': %+v owner=%q", it, owner)
	}

	// alice 删除：共享池有同名（全局行）→ 落墓碑，压制全局行
	deletePref("alice", "g-a")
	if it, _ := getPrefMerged("alice", "g-a"); it != nil {
		t.Fatalf("墓碑应压制全局行: %+v", it)
	}
	if items := listPrefs("alice"); len(items) != 1 {
		t.Fatalf("墓碑后合并视图不应含被压制的全局行: %v", items)
	}
	// 其他用户不受 alice 墓碑影响
	if items := listPrefs("nobody"); len(items) != 2 {
		t.Fatalf("他人视图应仍含全局行: %v", items)
	}

	// 再次导入：overwritten=true，title 覆盖为源文件值
	imported = importPrefFiles("", prefsRoot())
	if len(imported) != 2 || imported[0]["overwritten"] != true {
		t.Fatalf("重复导入应标记 overwritten: %v", imported)
	}
}

// TestSplitPrefMD 验证 PREF.md frontmatter 拆分：标准格式与非标准格式。
func TestSplitPrefMD(t *testing.T) {
	fm, body := splitPrefMD("---\nname: a\ntitle: t\ndescription: d\n---\n\n正文")
	if fm.Name != "a" || fm.Title != "t" || fm.Description != "d" || body != "正文" {
		t.Fatalf("标准格式解析错误: %+v body=%q", fm, body)
	}
	fm, body = splitPrefMD("# 无 frontmatter\n正文")
	if fm.Name != "" || body != "# 无 frontmatter\n正文" {
		t.Fatalf("非标准格式应全文为正文: %+v body=%q", fm, body)
	}
}

// TestImportBadPath 验证源目录不可读（不存在/无权限）时 import panic（经 tool.Exec
// 的 act.Catch 转成 error），而非静默空结果。
func TestImportBadPath(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12999, tmp)

	bad := filepath.Join(tmp, "no-such-dir")
	mustPanic := func(what string, fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s 应 panic", what)
			}
		}()
		fn()
	}
	mustPanic("pref import 源目录不存在", func() { importPrefFiles("", bad) })
	mustPanic("skill 源目录不存在", func() { checkSkillRoot(bad) })

	// 无权限目录（root 绕过权限位，仅非 root 环境验证）
	if os.Geteuid() != 0 {
		noperm := filepath.Join(tmp, "noperm")
		os.MkdirAll(noperm, 0o000)
		defer os.Chmod(noperm, 0o755)
		mustPanic("pref import 无权限目录", func() { importPrefFiles("", noperm) })
		mustPanic("skill 无权限目录", func() { checkSkillRoot(noperm) })
	}
}
