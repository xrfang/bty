package serve

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/openai"
)

func TestSkillFilesAttachmentsAndAtomicValidation(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12997, tmp)
	register()
	scope := filepath.Join(tmp, "proj")
	if err := saveSkillFiles(scope, "flat-skill", "d", "body", map[string]string{"a.txt": "A"}); err != nil {
		t.Fatal(err)
	}
	if got := listSkillAttachments(skillBodyDir(scope, "flat-skill")); len(got) != 1 || got[0] != "a.txt" {
		t.Fatalf("附件清单异常: %v", got)
	}
	if err := saveSkillFiles(scope, "flat-skill", "d", "new", map[string]string{"../bad": "x"}); err == nil {
		t.Fatal("路径穿越附件应拒绝")
	}
	if got := readSkillBody(skillBodyDir(scope, "flat-skill")); got != "body" {
		t.Fatalf("失败写入破坏旧正文: %q", got)
	}
	if err := saveSkillFiles(scope, "flat-skill", "d", "evil", map[string]string{"SKILL.md": "evil"}); err == nil {
		t.Fatal("attachments 键为 SKILL.md 应拒绝")
	}
	if got := readSkillBody(skillBodyDir(scope, "flat-skill")); got != "body" {
		t.Fatalf("非法附件键破坏旧正文: %q", got)
	}
	if err := saveSkillFiles(scope, "flat-skill", "d", "evil", map[string]string{"SKILL.md": "---\nname: flat-skill\ndescription: d\n---\nevil"}); err == nil {
		t.Fatal("伪造 frontmatter 的 SKILL.md 附件键应拒绝")
	}
	if got := readSkillBody(skillBodyDir(scope, "flat-skill")); got != "body" {
		t.Fatalf("非法附件键覆盖旧正文: %q", got)
	}
	if err := deleteSkillAttachment(scope, "flat-skill", "a.txt"); err != nil {
		t.Fatal(err)
	}
	if !skillExistsOnDisk(scope, "flat-skill") {
		t.Fatal("删除附件不应删除主体")
	}
}

func TestImportSingleSkillRejectsNestedAndSymlink(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12998, tmp)
	register()
	src := filepath.Join(tmp, "src")
	os.MkdirAll(filepath.Join(src, "nested"), 0o755)
	os.WriteFile(filepath.Join(src, "SKILL.md"), []byte("---\nname: imported-skill\ndescription: d\n---\nbody"), 0o644)
	if err := importSingleSkill("", "imported-skill", src); err == nil {
		t.Fatal("子目录应拒绝")
	}
	os.Remove(filepath.Join(src, "nested"))
	os.Symlink(filepath.Join(src, "SKILL.md"), filepath.Join(src, "link"))
	if err := importSingleSkill("", "imported-skill", src); err == nil {
		t.Fatal("符号链接应拒绝")
	}
	os.Remove(filepath.Join(src, "link"))
	os.Remove(filepath.Join(src, "SKILL.md"))
	os.Symlink(filepath.Join(tmp, "missing.md"), filepath.Join(src, "SKILL.md"))
	if err := importSingleSkill("", "imported-skill", src); err == nil {
		t.Fatal("SKILL.md 符号链接应拒绝")
	}
}

func partsText(parts []openai.ContentPart) string { return parts[0].Text }

func TestSkillSavePreservesAndClearsAttachments(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12999, tmp)
	register()
	scope := filepath.Join(tmp, "proj")
	if err := saveSkillFiles(scope, "keep-skill", "d", "body", map[string]string{"a.txt": "A"}); err != nil {
		t.Fatal(err)
	}
	if err := saveSkillIn(scope, "keep-skill", "d", "updated"); err != nil {
		t.Fatal(err)
	}
	if got := listSkillAttachments(skillBodyDir(scope, "keep-skill")); len(got) != 1 || got[0] != "a.txt" {
		t.Fatalf("saveSkillIn 应保留附件: %v", got)
	}
	if err := saveSkillFiles(scope, "keep-skill", "d", "updated", nil); err != nil {
		t.Fatal(err)
	}
	if got := listSkillAttachments(skillBodyDir(scope, "keep-skill")); len(got) != 1 {
		t.Fatalf("nil 应保留附件: %v", got)
	}
	if err := saveSkillFiles(scope, "keep-skill", "d", "updated", map[string]string{}); err != nil {
		t.Fatal(err)
	}
	if got := listSkillAttachments(skillBodyDir(scope, "keep-skill")); len(got) != 0 {
		t.Fatalf("空 map 应清空附件: %v", got)
	}
	// 写侧限额与读侧对齐：附件数量或单个附件大小超限时必须报错拒绝写入。
	many := map[string]string{}
	for i := range maxAttachments + 1 {
		many[fmt.Sprintf("f%03d.txt", i)] = "x"
	}
	if err := saveSkillFiles(scope, "many-skill", "d", "body", many); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("附件数量超限应报错并写明上限 %d: %v", maxAttachments, err)
	}
	if skillExistsOnDisk(scope, "many-skill") {
		t.Fatal("附件数量超限不应写入磁盘")
	}
	big := strings.Repeat("x", maxAttachmentBytes+1)
	if err := saveSkillFiles(scope, "big-skill", "d", "body", map[string]string{"big.txt": big}); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d 字节", maxAttachmentBytes)) {
		t.Fatalf("单附件超限应报错并写明上限 %d 字节: %v", maxAttachmentBytes, err)
	}
	if skillExistsOnDisk(scope, "big-skill") {
		t.Fatal("单附件超限不应写入磁盘")
	}
	// 磁盘上已存在超限附件集时（如历史遗留），nil 保留旧附件必须报错中止。
	legacyDir := skillBodyDir(scope, "legacy-skill")
	if err := os.MkdirAll(legacyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for file := range many {
		if err := os.WriteFile(filepath.Join(legacyDir, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := saveSkillFiles(scope, "legacy-skill", "d", "updated", nil); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("附件超限时 nil 保留旧附件应报错并写明上限 %d: %v", maxAttachments, err)
	}
	entries, err := os.ReadDir(legacyDir)
	if err != nil {
		t.Fatal(err)
	}
	if n := len(entries); n != maxAttachments+1 {
		t.Fatalf("报错后磁盘附件数应保持 %d，实际 %d", maxAttachments+1, n)
	}
}

func TestManageSkillDeleteAttachmentValidation(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(13000, tmp)
	register()
	scope := filepath.Join(tmp, "proj")
	if err := saveSkillFiles(scope, "del-skill", "d", "body", map[string]string{"a.txt": "A", "b.txt": "B"}); err != nil {
		t.Fatal(err)
	}
	parts := manageSkillDelete(scope, "alice", manageSkillArgs{Action: "delete", Scope: "project", Name: "del-skill", Files: []string{"a.txt", "../bad"}})
	if !strings.Contains(partsText(parts), "invalid") {
		t.Fatalf("非法名应预检失败: %v", parts)
	}
	if got := listSkillAttachments(skillBodyDir(scope, "del-skill")); len(got) != 2 {
		t.Fatalf("预检失败不应删除附件: %v", got)
	}
	parts = manageSkillDelete(scope, "alice", manageSkillArgs{Action: "delete", Scope: "project", Name: "del-skill", Files: []string{}})
	if !strings.Contains(partsText(parts), "files 为空数组") {
		t.Fatalf("空数组不应删除主体: %v", parts)
	}
	if !skillExistsOnDisk(scope, "del-skill") {
		t.Fatal("空数组删除了主体")
	}
	parts = manageSkillDelete(scope, "alice", manageSkillArgs{Action: "delete", Scope: "project", Name: "del-skill", Files: []string{"a.txt", "a.txt"}})
	if !strings.Contains(partsText(parts), `"deleted_files":["a.txt"]`) {
		t.Fatalf("重复名应去重并回显实际删除: %v", parts)
	}
}

// TestImportSkillRejectsOverLimit 覆盖评审建议 2：两条导入入口（importSingleSkill /
// importSkillFilesPayload）与 saveSkillFiles 共用 validateSkillFiles 写前校验，
// 附件数量或单附件大小超限时必须拒绝且不落盘；恰好达到上限时仍应导入成功。
func TestImportSkillRejectsOverLimit(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12993, tmp)
	register()

	skillMD := func(name string) []byte {
		return []byte("---\nname: " + name + "\ndescription: d\n---\nbody")
	}
	manyFiles := func() map[string][]byte {
		files := map[string][]byte{}
		for i := range maxAttachments + 1 {
			files[fmt.Sprintf("f%03d.txt", i)] = []byte("x")
		}
		return files
	}

	// importSingleSkill：源目录附件数量超限
	src := filepath.Join(tmp, "src")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), skillMD("import-many"), 0o644); err != nil {
		t.Fatal(err)
	}
	for file := range manyFiles() {
		if err := os.WriteFile(filepath.Join(src, file), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := importSingleSkill("", "import-many", src); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("importSingleSkill 附件数量超限应报错并写明上限 %d: %v", maxAttachments, err)
	}
	if skillExistsOnDisk("", "import-many") {
		t.Fatal("importSingleSkill 超限不应落盘")
	}

	// importSkillFilesPayload：数量超限、单附件超限均拒绝
	payload := skillWriteFiles{"SKILL.md": skillMD("import-payload")}
	maps.Copy(payload, manyFiles())
	if err := importSkillFilesPayload("", "import-payload", payload); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d", maxAttachments)) {
		t.Fatalf("importSkillFilesPayload 附件数量超限应报错并写明上限 %d: %v", maxAttachments, err)
	}
	if skillExistsOnDisk("", "import-payload") {
		t.Fatal("importSkillFilesPayload 数量超限不应落盘")
	}
	big := skillWriteFiles{
		"SKILL.md": skillMD("import-big"),
		"big.txt":  []byte(strings.Repeat("x", maxAttachmentBytes+1)),
	}
	if err := importSkillFilesPayload("", "import-big", big); err == nil ||
		!strings.Contains(err.Error(), fmt.Sprintf("上限 %d 字节", maxAttachmentBytes)) {
		t.Fatalf("importSkillFilesPayload 单附件超限应报错并写明上限 %d 字节: %v", maxAttachmentBytes, err)
	}
	if skillExistsOnDisk("", "import-big") {
		t.Fatal("importSkillFilesPayload 单附件超限不应落盘")
	}

	// 对照组：恰好 maxAttachments 个附件的 payload 应导入成功，确认拒绝不是误判。
	ok := skillWriteFiles{"SKILL.md": skillMD("import-ok")}
	for i := range maxAttachments {
		ok[fmt.Sprintf("f%03d.txt", i)] = []byte("x")
	}
	if err := importSkillFilesPayload("", "import-ok", ok); err != nil {
		t.Fatalf("恰好 %d 个附件应允许导入: %v", maxAttachments, err)
	}
	if got := listSkillAttachments(skillBodyDir("", "import-ok")); len(got) != maxAttachments {
		t.Fatalf("导入后应有 %d 个附件，实际 %d", maxAttachments, len(got))
	}
}
