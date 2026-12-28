package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
)

// setupPrefShareEnv 建两个 admin（boss/second）与一个普通用户（alice）。
func setupPrefShareEnv(t *testing.T) {
	t.Helper()
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"boss", "x", 1, "Boss")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"second", "x", 1, "Second")
	dbop.Exec(cf.DB(), `INSERT INTO users (login, passwd, admin, name) VALUES (?,?,?,?)`,
		"alice", "x", 0, "Alice")
}

// findPrefItem 在合并视图中按名字查找条目。
func findPrefItem(items []prefItem, name string) *prefItem {
	for i := range items {
		if items[i].Name == name {
			return &items[i]
		}
	}
	return nil
}

// countPrefRows 统计某用户全部 pref 行（含墓碑）。
func countPrefRows(t *testing.T, login string) int64 {
	t.Helper()
	var n int64
	if err := cf.DB().QueryRow(`SELECT COUNT(*) FROM pref WHERE login = ?`, login).Scan(&n); err != nil {
		t.Fatalf("统计 pref 行失败: %v", err)
	}
	return n
}

// TestPrefMergedView 验证合并视图：shared / overridden / private 标注与私有优先回落。
func TestPrefMergedView(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()
	setupPrefShareEnv(t)

	// admin 保存（经 prefScope 归一化落 login='' 全局行）→ alice 视图中为 shared
	if err := savePref(prefScope("boss"), "rule-a", "规则A", "正文A"); err != nil {
		t.Fatalf("admin 保存失败: %v", err)
	}
	items := listPrefs("alice")
	it := findPrefItem(items, "rule-a")
	if it == nil || it.Source != "shared" || it.Title != "规则A" {
		t.Fatalf("alice 视图应含 shared rule-a，got %+v", it)
	}

	// alice 建同名副本 → overridden，标题取本人副本
	if err := savePref("alice", "rule-a", "爱丽丝版", "私有正文"); err != nil {
		t.Fatalf("alice 保存副本失败: %v", err)
	}
	items = listPrefs("alice")
	it = findPrefItem(items, "rule-a")
	if it == nil || it.Source != "overridden" || it.Title != "爱丽丝版" {
		t.Fatalf("应标 overridden 且标题取本人副本，got %+v", it)
	}

	// getPrefMerged：私有优先
	if p, owner := getPrefMerged("alice", "rule-a"); p == nil || owner != "alice" || p.Body != "私有正文" {
		t.Fatalf("应命中私有行 owner=alice，got %+v owner=%q", p, owner)
	}
	// 删除副本：共享池有同名 → 留空壳墓碑，条目对本人整体消失（不回退共享版）
	if err := deletePref("alice", "rule-a"); err != nil {
		t.Fatalf("删除本人副本失败: %v", err)
	}
	if p, _ := getPrefMerged("alice", "rule-a"); p != nil {
		t.Fatalf("删除后应彻底消失，got %+v", p)
	}
	if findPrefItem(listPrefs("alice"), "rule-a") != nil {
		t.Fatal("删除后列表不应再出现该条目")
	}
	if getPref("alice", "rule-a") != nil {
		t.Fatal("墓碑行不应被 getPref 视为存在")
	}
	// 其他用户不受影响：second 仍能看到共享条目
	if p, owner := getPrefMerged("second", "rule-a"); p == nil || owner != "" {
		t.Fatalf("second 应仍可见共享条目，got %+v owner=%q", p, owner)
	}

	// boss 自己视图（同样经 prefScope 读全局行）：source=private
	items = listPrefs(prefScope("boss"))
	if it = findPrefItem(items, "rule-a"); it == nil || it.Source != "private" {
		t.Fatalf("boss 视图中全局行应 private，got %+v", it)
	}
}

// TestPrefCrossAdminScope 验证 admin 即全局：两个 admin 保存同名 pref 都落在
// login=” 的同一全局行上（后者 upsert 覆盖前者），不存在 admin 私人 pref。
func TestPrefCrossAdminScope(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12996, tmp)
	register()
	setupPrefShareEnv(t)

	if err := savePref(prefScope("boss"), "dup", "老板版", "B"); err != nil {
		t.Fatalf("boss 保存失败: %v", err)
	}
	if n := countPrefRows(t, ""); n != 1 {
		t.Fatalf("boss 保存应落 login='' 全局行，got %d 行", n)
	}
	// second admin 保存同名：作用于同一全局行（upsert 覆盖），不报重名
	if err := savePref(prefScope("second"), "dup", "二号版", "S"); err != nil {
		t.Fatalf("second 保存同名应 upsert 全局行: %v", err)
	}
	if n := countPrefRows(t, ""); n != 1 {
		t.Fatalf("两个 admin 保存同名应只有一条全局行，got %d 行", n)
	}
	if p := getPref("", "dup"); p == nil || p.Title != "二号版" {
		t.Fatalf("全局行应被 second 覆盖: %+v", p)
	}
	// 普通用户与另一 admin 都读到覆盖后的全局行
	if p, owner := getPrefMerged("alice", "dup"); p == nil || owner != "" || p.Title != "二号版" {
		t.Fatalf("alice 应命中全局行 owner='': %+v owner=%q", p, owner)
	}
	// admin 删除即删全局行，second 可重建同名
	if err := deletePref(prefScope("boss"), "dup"); err != nil {
		t.Fatalf("boss 删除失败: %v", err)
	}
	if n := countPrefRows(t, ""); n != 0 {
		t.Fatalf("admin 删除应真删全局行不留墓碑，got %d 行", n)
	}
	if err := savePref(prefScope("second"), "dup", "二号版v2", "S2"); err != nil {
		t.Fatalf("删除后 second 重建同名应成功: %v", err)
	}
}

// TestPrefNoSharedQuota 验证共享池配额已取消：admin 可建超过 20 条共享条目。
func TestPrefNoSharedQuota(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12995, tmp)
	register()
	setupPrefShareEnv(t)

	for i := range 25 {
		if err := savePref(prefScope("boss"), fmt.Sprintf("sp-%02d", i), "标题", "正文"); err != nil {
			t.Fatalf("第 %d 条保存失败: %v", i+1, err)
		}
	}
	// 覆盖本人已有行不受限
	if err := savePref(prefScope("boss"), "sp-00", "标题v2", "正文v2"); err != nil {
		t.Fatalf("覆盖既有行不应受限: %v", err)
	}
}

// TestPrefTombstoneQuota 验证墓碑不占配额：落墓碑后仍可建满 200 条，第 201 条才报上限。
func TestPrefTombstoneQuota(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12994, tmp)
	register()
	setupPrefShareEnv(t)

	if err := savePref(prefScope("boss"), "shared-x", "共享条目", "正文"); err != nil {
		t.Fatalf("admin 保存失败: %v", err)
	}
	for i := range 199 {
		if err := savePref("alice", fmt.Sprintf("p-%03d", i), "标题", "正文"); err != nil {
			t.Fatalf("造数 #%d: %v", i, err)
		}
	}
	// 删除共享条目 → 落墓碑（此时 alice 名下 200 行，其中 1 行是墓碑）
	if err := deletePref("alice", "shared-x"); err != nil {
		t.Fatalf("删除共享条目失败: %v", err)
	}
	if n := countPrefRows(t, "alice"); n != 200 {
		t.Fatalf("应留 1 条墓碑 + 199 条私有，got %d", n)
	}
	// 墓碑不占额度：第 200 条私有仍可建
	if err := savePref("alice", "p-199", "标题", "正文"); err != nil {
		t.Fatalf("墓碑不应占用配额: %v", err)
	}
	// 到 200 条非墓碑后新增才报上限
	err := savePref("alice", "p-200", "标题", "正文")
	if err == nil || !strings.Contains(err.Error(), "上限") {
		t.Fatalf("第 201 条应报上限，got err=%v", err)
	}
}

// TestPrefDeleteIdempotent 验证删除：共享池无同名时纯删不留残渣、重复删除幂等。
func TestPrefDeleteIdempotent(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12993, tmp)
	register()
	setupPrefShareEnv(t)

	// 纯本人条目：删除后不留行
	if err := savePref("alice", "own-only", "本人条目", "正文"); err != nil {
		t.Fatalf("保存失败: %v", err)
	}
	if err := deletePref("alice", "own-only"); err != nil {
		t.Fatalf("删除本人条目失败: %v", err)
	}
	if n := countPrefRows(t, "alice"); n != 0 {
		t.Fatalf("共享池无同名时不应留残渣，got %d 行", n)
	}
	// 删不存在的名字：静默成功（幂等），不写任何行
	if err := deletePref("alice", "no-such"); err != nil {
		t.Fatalf("删除不存在名字应幂等成功: %v", err)
	}
	if n := countPrefRows(t, "alice"); n != 0 {
		t.Fatalf("删除不存在名字不应写行，got %d 行", n)
	}

	// 共享池同名：第一次落墓碑，第二次仍幂等且墓碑行唯一
	if err := savePref(prefScope("boss"), "shared-only", "共享条目", "正文"); err != nil {
		t.Fatalf("admin 保存失败: %v", err)
	}
	for i := range 2 {
		if err := deletePref("alice", "shared-only"); err != nil {
			t.Fatalf("第 %d 次删除共享条目失败: %v", i+1, err)
		}
	}
	if n := countPrefRows(t, "alice"); n != 1 {
		t.Fatalf("墓碑行应唯一，got %d 行", n)
	}
	if p, _ := getPrefMerged("alice", "shared-only"); p != nil {
		t.Fatalf("墓碑后不应命中，got %+v", p)
	}
	// 共享池其他用户仍可见，且 admin 更新共享条目不解除墓碑
	if p, owner := getPrefMerged("second", "shared-only"); p == nil || owner != "" {
		t.Fatalf("second 应仍可见全局行，got %+v owner=%q", p, owner)
	}
	if err := savePref(prefScope("boss"), "shared-only", "共享条目v2", "正文v2"); err != nil {
		t.Fatalf("admin 更新失败: %v", err)
	}
	if p, _ := getPrefMerged("alice", "shared-only"); p != nil {
		t.Fatalf("admin 更新后不应复活，got %+v", p)
	}
	// 本人重新保存同名即覆盖墓碑（title 非空 → 不再是墓碑）
	if err := savePref("alice", "shared-only", "爱丽丝版", "私有正文"); err != nil {
		t.Fatalf("覆盖墓碑失败: %v", err)
	}
	if p, owner := getPrefMerged("alice", "shared-only"); p == nil || owner != "alice" || p.Title != "爱丽丝版" {
		t.Fatalf("保存后应命中本人行，got %+v owner=%q", p, owner)
	}

	// admin 删掉共享条目后重建同名（新行而非改旧行）：本人墓碑依旧压制，不复活
	if err := savePref(prefScope("boss"), "shared-rebuild", "共享v1", "正文v1"); err != nil {
		t.Fatalf("admin 首次保存失败: %v", err)
	}
	if err := deletePref("alice", "shared-rebuild"); err != nil {
		t.Fatalf("删除共享条目失败: %v", err)
	}
	if err := deletePref(prefScope("boss"), "shared-rebuild"); err != nil {
		t.Fatalf("admin 删除自身条目失败: %v", err)
	}
	if err := savePref(prefScope("boss"), "shared-rebuild", "共享v2", "正文v2"); err != nil {
		t.Fatalf("admin 重建同名失败: %v", err)
	}
	if p, _ := getPrefMerged("alice", "shared-rebuild"); p != nil {
		t.Fatalf("admin 重建同名后本人不应复活，got %+v", p)
	}
	if findPrefItem(listPrefs("alice"), "shared-rebuild") != nil {
		t.Fatal("重建后本人列表仍不应出现该条目")
	}
	if p, owner := getPrefMerged("second", "shared-rebuild"); p == nil || owner != "" {
		t.Fatalf("其他 admin 应可见重建后的全局行，got %+v owner=%q", p, owner)
	}
}

// TestPrefSaveRejectsEmptyTitle 验证空 title 由删除独占：savePref 拒绝空/空白 title。
func TestPrefSaveRejectsEmptyTitle(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12992, tmp)
	register()
	setupPrefShareEnv(t)

	for _, title := range []string{"", "   ", "\t\n"} {
		err := savePref("alice", "no-title", title, "正文")
		if err == nil || !strings.Contains(err.Error(), "title 不能为空") {
			t.Fatalf("title=%q 应被拒绝，got err=%v", title, err)
		}
	}
	if n := countPrefRows(t, "alice"); n != 0 {
		t.Fatalf("被拒绝的保存不应写行，got %d 行", n)
	}
}

// TestPrefUpsertBumpsUpdated 验证 upsert 覆盖既有行时 updated 前进。
// 触发器已删，updated 靠各 upsert 的 DO UPDATE 分支显式写入，漏写就会停在旧值。
func TestPrefUpsertBumpsUpdated(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12991, tmp)
	register()
	setupPrefShareEnv(t)

	// 把 updated 拨回旧值，免去 sleep 等待秒级时间前进
	age := func(login, name string) {
		t.Helper()
		dbop.Exec(cf.DB(), `UPDATE pref SET updated = 1000 WHERE login = ? AND name = ?`, login, name)
	}
	updatedOf := func(login, name string) int64 {
		t.Helper()
		var v int64
		if err := cf.DB().QueryRow(`SELECT updated FROM pref WHERE login = ? AND name = ?`, login, name).Scan(&v); err != nil {
			t.Fatalf("读 pref.updated 失败(%s/%s): %v", login, name, err)
		}
		return v
	}

	// 1) 本人覆盖保存
	if err := savePref("alice", "p-save", "标题1", "正文1"); err != nil {
		t.Fatalf("首次保存失败: %v", err)
	}
	age("alice", "p-save")
	if err := savePref("alice", "p-save", "标题2", "正文2"); err != nil {
		t.Fatalf("覆盖保存失败: %v", err)
	}
	if v := updatedOf("alice", "p-save"); v <= 1000 {
		t.Fatalf("覆盖保存后 updated 应前进，got %d", v)
	}

	// 2) 共享池同名删除落墓碑（重复删除即覆盖已有墓碑）
	if err := savePref(prefScope("boss"), "p-tomb", "共享条目", "正文"); err != nil {
		t.Fatalf("admin 保存失败: %v", err)
	}
	if err := deletePref("alice", "p-tomb"); err != nil {
		t.Fatalf("首次落墓碑失败: %v", err)
	}
	age("alice", "p-tomb")
	if err := deletePref("alice", "p-tomb"); err != nil {
		t.Fatalf("二次落墓碑失败: %v", err)
	}
	if v := updatedOf("alice", "p-tomb"); v <= 1000 {
		t.Fatalf("重复删除覆盖墓碑后 updated 应前进，got %d", v)
	}

	// 3) 导入覆盖既有行
	src := t.TempDir()
	dir := filepath.Join(src, "p-imp")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatalf("建源目录失败: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "PREF.md"),
		[]byte("---\nname: p-imp\ntitle: 导入标题\n---\n\n正文\n"), 0644); err != nil {
		t.Fatalf("写源文件失败: %v", err)
	}
	if out := importPrefFiles("alice", src); len(out) != 1 || out[0]["overwritten"] != false {
		t.Fatalf("首次导入结果错误: %v", out)
	}
	age("alice", "p-imp")
	if out := importPrefFiles("alice", src); len(out) != 1 || out[0]["overwritten"] != true {
		t.Fatalf("二次导入应覆盖既有行: %v", out)
	}
	if v := updatedOf("alice", "p-imp"); v <= 1000 {
		t.Fatalf("导入覆盖后 updated 应前进，got %d", v)
	}
}
