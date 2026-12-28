package serve

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// TestRebuildConcurrent 并发 save 不应触发 UNIQUE(scope,name) 冲突
// （回归：同一回合并行两个 skill_manage save 曾因 rebuild 竞争报裸约束错误）。
func TestRebuildConcurrent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12994, tmp)
	register()
	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0o755)

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if err := saveSkillIn(workdir, sprintf("c-%02d", i), "d", "b"); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("并发 save 失败: %v", err)
	}
	if n := len(listSkillsIn(workdir)); n != 20 {
		t.Fatalf("索引应有 20 条，got %d", n)
	}
}

// TestSkillManageImport skill_manage import action：admin 重建全局索引并返回清单；
// 非 admin 拒绝（forbidden）。
func TestSkillManageImport(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12995, tmp)
	register()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('admin','x',1,'Admin')`)
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('alice','x',0,'Alice')`)
	defer rebuildSkillIndex("")

	// 全局分区落一个 SKILL.md，但不重建索引（模拟索引缺失）
	name, desc := "import-probe", "import 探针 skill"
	if err := saveSkillIn("", name, desc, "body"); err != nil {
		t.Fatalf("saveSkillIn: %v", err)
	}
	deleteSkillIn("", name)
	if err := saveSkillIn("", name, desc, "body"); err != nil {
		t.Fatalf("resave: %v", err)
	}
	// 上面的 save 会重建索引；先删索引条目再 import，验证 import 确实重建
	rebuildSkillIndex(filepath.Join(tmp, "proj"))

	// 非 admin：forbidden
	out := execAction(t, newManageSkillTool(tmp, "alice", false), "import", map[string]any{})
	if out["ok"] == true {
		t.Fatalf("非 admin import 应被拒绝: %v", out)
	}

	// admin 但缺 name/from：invalid
	out = execAction(t, newManageSkillTool(tmp, "admin", false), "import", map[string]any{})
	if out["ok"] == true {
		t.Fatalf("缺 name/from 的 import 应报 invalid: %v", out)
	}

	// import 携带 scope 参数：invalid（import 一律视为 global 分区，不接受 scope）
	out = execAction(t, newManageSkillTool(tmp, "admin", false), "import", map[string]any{"name": name, "from": skillsRoot(), "scope": "project"})
	if out["ok"] == true {
		t.Fatalf("import 携带 scope 应报 invalid: %v", out)
	}

	// admin：从单个源目录导入
	src := filepath.Join(tmp, "single-src")
	os.MkdirAll(src, 0o755)
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: "+desc+"\n---\nbody"), 0o644)
	out = execAction(t, newManageSkillTool(tmp, "admin", false), "import", map[string]any{"name": name, "from": src})
	if out["ok"] != true {
		t.Fatalf("admin import 应成功: %v", out)
	}
	if getSkillIn("", name) == nil {
		t.Fatalf("import 后全局索引应含 %q", name)
	}
	deleteSkillIn("", name)
}

// TestSkillImportFiles import 落盘链路：从外部源目录导入 5 条 skill，
// 验证 FS 拷贝、全局索引重建、正文可读、delete 清理。
// （回归：import 曾只重建索引不拷贝正文，导致 skill_load 读不到 body 的假成功。）
func TestSkillImportFiles(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()

	// 构造源目录：5 个含 SKILL.md 的子目录 + 1 个不含（应跳过）
	src := filepath.Join(tmp, "src")
	names := []string{"imp-a", "imp-b", "imp-c", "imp-d", "imp-e"}
	for _, n := range names {
		dir := filepath.Join(src, n)
		os.MkdirAll(dir, 0o755)
		os.WriteFile(filepath.Join(dir, "SKILL.md"),
			[]byte("---\nname: "+n+"\ndescription: 导入测试 "+n+"\n---\n\n# "+n+"\n\n正文内容 "+n+"\n"), 0o644)
	}
	os.MkdirAll(filepath.Join(src, "not-a-skill"), 0o755)

	imported := importSkillFiles(src)
	if len(imported) != len(names) {
		t.Fatalf("应导入 %d 条，got %d: %v", len(names), len(imported), imported)
	}

	// FS：正文已拷入 skillsRoot
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(skillsRoot(), n, "SKILL.md"))
		if err != nil {
			t.Fatalf("SKILL.md 未落盘 %s: %v", n, err)
		}
		if !strings.Contains(string(data), "正文内容 "+n) {
			t.Fatalf("SKILL.md 内容不符 %s: %q", n, data)
		}
	}
	if _, err := os.Stat(filepath.Join(skillsRoot(), "not-a-skill")); err == nil {
		t.Fatal("无 SKILL.md 的目录不应被拷贝")
	}

	// 索引：全局分区含全部条目，且 body 可读
	for _, n := range names {
		it := getSkillIn("", n)
		if it == nil {
			t.Fatalf("全局索引缺 %s", n)
		}
		if it.Body == "" || !strings.Contains(it.Body, "正文内容 "+n) {
			t.Fatalf("skill_load 应能读到正文 %s: %q", n, it.Body)
		}
	}

	// 再次 import（覆盖语义）后索引不重复、正文仍在
	importSkillFiles(src)
	if n := len(listSkills()); n != len(names) {
		t.Fatalf("重复 import 后索引应仍为 %d 条，got %d", len(names), n)
	}

	// delete 清理：FS 与索引同时移除
	for _, n := range names {
		if err := deleteSkillIn("", n); err != nil {
			t.Fatalf("delete %s: %v", n, err)
		}
		if getSkillIn("", n) != nil {
			t.Fatalf("delete 后索引仍含 %s", n)
		}
		if _, err := os.Stat(filepath.Join(skillsRoot(), n)); !os.IsNotExist(err) {
			t.Fatalf("delete 后 FS 仍存在 %s", n)
		}
	}
}

// TestSkillImportNameKey 以 frontmatter name 为主键的导入行为：
// 1) 源目录名 ≠ frontmatter name 时按 name 落盘与索引；
// 2) frontmatter name 非法（大写/空/中文）的目录跳过；
// 3) 两个源目录 frontmatter name 相同（目录名不同）时后者覆盖前者，仅一条。
func TestSkillImportNameKey(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()

	src := filepath.Join(tmp, "src")
	mk := func(dir, name string) {
		d := filepath.Join(src, dir)
		os.MkdirAll(d, 0o755)
		os.WriteFile(filepath.Join(d, "SKILL.md"),
			[]byte("---\nname: "+name+"\ndescription: 名称主键测试\n---\n\n正文 "+dir+"\n"), 0o644)
	}
	mk("dir-x", "fm-x")       // 目录名 ≠ name
	mk("bad-caps", "BadName") // 非法：大写
	mk("bad-empty", "")       // 非法：空
	mk("bad-cjk", "中文名")      // 非法：中文
	mk("dup-1", "dup-skill")  // 重名：前者
	mk("dup-2", "dup-skill")  // 重名：后者覆盖

	imported := importSkillFiles(src)
	if len(imported) != 2 {
		t.Fatalf("应导入 2 条（fm-x, dup-skill），got %d: %v", len(imported), imported)
	}

	// 落盘目录为 frontmatter name，源目录名不落盘
	if _, err := os.Stat(filepath.Join(skillsRoot(), "fm-x", "SKILL.md")); err != nil {
		t.Fatalf("应按 frontmatter name 落盘 fm-x: %v", err)
	}
	if _, err := os.Stat(filepath.Join(skillsRoot(), "dir-x")); !os.IsNotExist(err) {
		t.Fatal("不应以源目录名落盘 dir-x")
	}
	for _, bad := range []string{"bad-caps", "bad-empty", "bad-cjk", "BadName"} {
		if _, err := os.Stat(filepath.Join(skillsRoot(), bad)); !os.IsNotExist(err) {
			t.Fatalf("非法 name 目录不应落盘: %s", bad)
		}
	}

	// 索引条目为 frontmatter name；重名后者覆盖（ReadDir 按目录名序，dup-2 在后）
	it := getSkillIn("", "fm-x")
	if it == nil || !strings.Contains(it.Body, "正文 dir-x") {
		t.Fatalf("索引应含 fm-x 且正文正确: %+v", it)
	}
	it = getSkillIn("", "dup-skill")
	if it == nil || !strings.Contains(it.Body, "正文 dup-2") {
		t.Fatalf("重名应后者覆盖前者: %+v", it)
	}
	if n := len(listSkills()); n != 2 {
		t.Fatalf("索引应 2 条，got %d", n)
	}
}

// TestDeleteGlobalCleansMirrors 全局 delete 后应清理各项目分区中的镜像行；
// 对不存在落盘目录的 delete 应报错而非假成功。
// （回归：全局条目被镜像进项目分区 DB，delete 缺省 scope=project 时
// RemoveAll 对不存在路径静默返回 nil，导致 ok:true 但全局条目删不掉。）
func TestDeleteGlobalCleansMirrors(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0o755)

	name, desc := "del-probe", "delete 探针 skill"
	if err := saveSkillIn("", name, desc, "body"); err != nil {
		t.Fatalf("saveSkillIn: %v", err)
	}
	// 项目分区触发 rebuild，全局条目被镜像进来
	rebuildSkillIndex(workdir)
	if getSkillIn(workdir, name) == nil {
		t.Fatalf("镜像行应存在")
	}

	// 项目分区 delete 镜像行：目录不存在，应报错
	if err := deleteSkillIn(workdir, name); err == nil {
		t.Fatalf("对不存在落盘目录的 delete 应报错")
	}
	// 全局 delete 成功后，项目分区镜像行应被清理
	if err := deleteSkillIn("", name); err != nil {
		t.Fatalf("deleteSkillIn(global): %v", err)
	}
	if getSkillIn("", name) != nil {
		t.Fatalf("全局条目应已删除")
	}
	if getSkillIn(workdir, name) != nil {
		t.Fatalf("项目分区镜像行应已被清理")
	}
	if skillExistsOnDisk("", name) {
		t.Fatalf("落盘目录应已删除")
	}
}

// TestMigrateProjectSkillDirs 项目分区目录名自动迁移与通知：
// 偏差目录迁移、目标被占冲突跳过、非法 name 跳过、通知发布与解除后清除。
func TestMigrateProjectSkillDirs(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES ('admin','x',1,'Admin')`)
	workdir := filepath.Join(tmp, "proj")
	root := projectSkillsRoot(workdir)
	os.MkdirAll(filepath.Join(root, "misnamed"), 0o755)
	os.WriteFile(filepath.Join(root, "misnamed", "SKILL.md"),
		[]byte("---\nname: renamed-ok\ndescription: 迁移探针\n---\nbody"), 0o644)
	os.MkdirAll(filepath.Join(root, "clashing"), 0o755)
	os.WriteFile(filepath.Join(root, "clashing", "SKILL.md"),
		[]byte("---\nname: occupied\ndescription: 冲突探针\n---\nbody"), 0o644)
	os.MkdirAll(filepath.Join(root, "occupied"), 0o755) // 冲突目标已存在
	os.MkdirAll(filepath.Join(root, "badname"), 0o755)
	os.WriteFile(filepath.Join(root, "badname", "SKILL.md"),
		[]byte("---\nname: Bad_Name\ndescription: 非法探针\n---\nbody"), 0o644)
	os.MkdirAll(filepath.Join(root, "nofm"), 0o755)
	os.WriteFile(filepath.Join(root, "nofm", "SKILL.md"), []byte("no frontmatter"), 0o644)
	os.MkdirAll(filepath.Join(root, "noskill"), 0o755) // 无 SKILL.md：静默忽略

	rebuildSkillIndex(workdir)

	// 偏差目录已迁移并收录
	if _, err := os.Stat(filepath.Join(root, "renamed-ok")); err != nil {
		t.Fatalf("misnamed 应迁移为 renamed-ok: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "misnamed")); !os.IsNotExist(err) {
		t.Fatalf("旧目录 misnamed 应不存在")
	}
	names := map[string]bool{}
	for _, it := range listSkillsIn(workdir) {
		names[it.Name] = true
	}
	if !names["renamed-ok"] {
		t.Fatalf("renamed-ok 应进索引: %v", names)
	}
	if names["occupied"] || names["Bad_Name"] || names["nofm"] {
		t.Fatalf("冲突/非法/无 frontmatter 条目不应进索引: %v", names)
	}

	// 通知：冲突 + 非法（含无 frontmatter）发布，ident 确定性
	wantIdents := []string{
		"skill-conflict:" + workdir + ":clashing",
		"skill-invalid:" + workdir + ":badname",
		"skill-invalid:" + workdir + ":nofm",
	}
	for _, ident := range wantIdents {
		row := dbop.QueryRow(cf.DB(), `SELECT body FROM notifications WHERE ident=?`, ident)
		if row == nil {
			t.Fatalf("应发布通知 %s", ident)
		}
		if row.Str("body") == "" {
			t.Fatalf("通知 %s body 不应为空", ident)
		}
	}

	// 问题解除后再次 rebuild：通知清除，迁移结果保留
	os.RemoveAll(filepath.Join(root, "clashing"))
	os.RemoveAll(filepath.Join(root, "badname"))
	os.RemoveAll(filepath.Join(root, "nofm"))
	rebuildSkillIndex(workdir)
	for _, ident := range wantIdents {
		if row := dbop.QueryRow(cf.DB(), `SELECT ident FROM notifications WHERE ident=?`, ident); row != nil {
			t.Fatalf("问题解除后通知 %s 应被清除", ident)
		}
	}
	if _, err := os.Stat(filepath.Join(root, "renamed-ok")); err != nil {
		t.Fatalf("迁移结果应保留: %v", err)
	}
}
