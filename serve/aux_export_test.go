package serve

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// openExportZip 解析导出字节流为 name -> 内容 映射，并校验 zip 结构合法。
func openExportZip(t *testing.T, data []byte) map[string][]byte {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("zip 解析失败: %v", err)
	}
	out := map[string][]byte{}
	for _, f := range zr.File {
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("打开 %s 失败: %v", f.Name, err)
		}
		var buf bytes.Buffer
		buf.ReadFrom(rc)
		rc.Close()
		out[f.Name] = buf.Bytes()
	}
	return out
}

// TestExportPrefs 正常导出：frontmatter 合成正确、运行期字段不写入、平铺路径。
func TestExportPrefs(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12990, tmp)
	if err := savePref("alice", "my-pref", "我的偏好", "正文内容\n第二行"); err != nil {
		t.Fatalf("savePref: %v", err)
	}
	data, err := buildPrefsZip("alice", []string{"my-pref"})
	if err != nil {
		t.Fatalf("buildPrefsZip: %v", err)
	}
	files := openExportZip(t, data)
	md, ok := files[filepath.Join("my-pref", "PREF.md")]
	if !ok {
		t.Fatalf("zip 缺少 my-pref/PREF.md: %v", files)
	}
	fm, body := splitPrefMD(string(md))
	if fm.Name != "my-pref" || fm.Title != "我的偏好" {
		t.Fatalf("frontmatter 错误: %+v", fm)
	}
	if body != "正文内容\n第二行" {
		t.Fatalf("body 错误: %q", body)
	}
	// 运行期字段不写入
	s := string(md)
	for _, k := range []string{"usage", "rank", "updated", "source"} {
		if strings.Contains(s, k+":") {
			t.Fatalf("PREF.md 不应含运行期字段 %s: %s", k, s)
		}
	}
	if _, ok := files["manifest.json"]; ok {
		t.Fatalf("导出不应含 manifest.json: %v", files)
	}
}

// TestExportSkills 正常导出：SKILL.md + 附件原样字节、平铺路径（scope 不进导出物）。
func TestExportSkills(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12991, tmp)
	if err := saveSkillIn("", "g-skill", "全局技能", "全局正文"); err != nil {
		t.Fatalf("saveSkillIn global: %v", err)
	}
	// 全局条目加二进制附件
	attach := filepath.Join(skillsRoot(), "g-skill", "data.bin")
	os.WriteFile(attach, []byte{0x00, 0x01, 0xFF, 0xFE}, 0o644)

	workdir := filepath.Join(tmp, "proj")
	os.MkdirAll(workdir, 0o755)
	if err := saveSkillIn(workdir, "p-skill", "项目技能", "项目正文"); err != nil {
		t.Fatalf("saveSkillIn project: %v", err)
	}

	data, err := buildSkillsZip([]skillExportEntry{
		{Name: "g-skill", Scope: ""},
		{Name: "p-skill", Scope: workdir},
	})
	if err != nil {
		t.Fatalf("buildSkillsZip: %v", err)
	}
	files := openExportZip(t, data)
	if got := files[filepath.Join("g-skill", "SKILL.md")]; !strings.Contains(string(got), "全局正文") {
		t.Fatalf("全局 SKILL.md 内容错误: %q", got)
	}
	if got := files[filepath.Join("g-skill", "data.bin")]; !bytes.Equal(got, []byte{0x00, 0x01, 0xFF, 0xFE}) {
		t.Fatalf("二进制附件字节不一致: %v", got)
	}
	if got := files[filepath.Join("p-skill", "SKILL.md")]; !strings.Contains(string(got), "项目正文") {
		t.Fatalf("项目 SKILL.md 内容错误: %q", got)
	}
	if _, ok := files["manifest.json"]; ok {
		t.Fatalf("导出不应含 manifest.json: %v", files)
	}
}

// TestExportErrors 墓碑行报错、条目缺失报错（D6 硬报错，不产出文件）。
func TestExportErrors(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12992, tmp)
	if err := savePref("alice", "gone", "待删", "正文"); err != nil {
		t.Fatalf("savePref: %v", err)
	}
	deletePref("alice", "gone") // 共享池无同名 → 直接删行；再造墓碑场景
	dbopExec(t, `INSERT INTO pref(login, name, title, body) VALUES('alice','tomb','','')`)

	if _, err := buildPrefsZip("alice", []string{"tomb"}); err == nil || !strings.Contains(err.Error(), "tomb") {
		t.Fatalf("墓碑行应报错: %v", err)
	}
	if _, err := buildPrefsZip("alice", []string{"no-such"}); err == nil || !strings.Contains(err.Error(), "no-such") {
		t.Fatalf("缺失 pref 应报错: %v", err)
	}
	if _, err := buildSkillsZip([]skillExportEntry{{Name: "no-such", Scope: ""}}); err == nil ||
		!strings.Contains(err.Error(), "no-such") {
		t.Fatalf("缺失 skill 应报错: %v", err)
	}
	// 硬报错不产出半成品：多条目时第一条失败即中止
	if _, err := buildPrefsZip("alice", []string{"no-such", "tomb"}); err == nil {
		t.Fatalf("多条目失败应中止")
	}
}

// TestExportSizeLimit 超过 50MB 软上限时报错，不截断。
func TestExportSizeLimit(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12993, tmp)
	if err := savePref("alice", "big", "大条目", strings.Repeat("x", 60<<20)); err != nil {
		t.Fatalf("savePref: %v", err)
	}
	_, err := buildPrefsZip("alice", []string{"big"})
	if err == nil || !strings.Contains(err.Error(), "50MB") {
		t.Fatalf("超限应报错: %v", err)
	}
}

// dbopExec 测试辅助：裸执行 SQL（测试内直接断言失败）。
func dbopExec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := cf.DB().Exec(sql, args...); err != nil {
		t.Fatalf("exec %q: %v", sql, err)
	}
}
