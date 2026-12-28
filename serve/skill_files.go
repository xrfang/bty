package serve

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.xrfang.cn/act"
	"gopkg.in/yaml.v3"
)

// skillWriteFiles 是单 skill 的完整文件集，键为扁平文件名（含 SKILL.md）。
type skillWriteFiles map[string][]byte

// validateSkillFiles 校验完整文件集：仅允许 SKILL.md 与根目录普通附件，
// 附件数量与单附件大小限额与读侧一致（SKILL.md 不计入也不受限额约束）。
func validateSkillFiles(files skillWriteFiles, name string) error {
	if len(files) == 0 {
		return fmt.Errorf("skill 文件集不能为空")
	}
	attachments := 0
	for file, data := range files {
		if file != "SKILL.md" && !validSkillAttachmentName(file) {
			return fmt.Errorf("skill 文件名非法（仅允许扁平附件）: %q", file)
		}
		if file == "SKILL.md" {
			fm, _ := splitSkillMD(string(data))
			n, err := checkEntryName(fm.Name)
			if err != nil || n != name {
				return fmt.Errorf("SKILL.md frontmatter name 必须为 %q", name)
			}
			if _, err := checkEntryDesc(fm.Description); err != nil {
				return err
			}
			continue
		}
		attachments++
		if len(data) > maxAttachmentBytes {
			return fmt.Errorf("skill 附件 %q 过大：%d 字节，超过上限 %d 字节", file, len(data), maxAttachmentBytes)
		}
	}
	if attachments > maxAttachments {
		return fmt.Errorf("skill 附件数量超限：共 %d 个，超过上限 %d", attachments, maxAttachments)
	}
	if _, ok := files["SKILL.md"]; !ok {
		return fmt.Errorf("缺少 SKILL.md")
	}
	return nil
}

// writeSkillFilesAtomic 在目标分区构建完整临时目录，校验后原子替换目标目录。
// 替换失败时恢复旧目录；任一步失败均不破坏已有 skill。
func writeSkillFilesAtomic(scope, name string, files skillWriteFiles) (err error) {
	defer act.Catch(&err)
	name = act.Ensure(checkEntryName(name)).Get[string](0)
	act.Assert(validateSkillFiles(files, name))
	root := skillsRoot()
	if scope != "" {
		root = projectSkillsRoot(scope)
	}
	act.Assert(os.MkdirAll(root, 0o755))
	tmp, err := os.MkdirTemp(root, ".skill-tmp-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	for file, data := range files {
		act.Assert(os.WriteFile(filepath.Join(tmp, file), data, 0o644))
	}
	dst := skillBodyDir(scope, name)
	backup := ""
	if _, err := os.Lstat(dst); err == nil {
		backup = tmp + "-old"
		act.Assert(os.Rename(dst, backup))
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		if backup != "" {
			_ = os.Rename(backup, dst)
		}
		return err
	}
	if backup != "" {
		act.Assert(os.RemoveAll(backup))
	}
	return nil
}

// importSingleSkill 是 LLM 单 skill 导入与 GUI 批量导入共享的底层。
// 源目录必须严格扁平，目标固定 global；整目录替换并继承 usage。
func importSingleSkill(scope, name, from string) (err error) {
	defer act.Catch(&err)
	name = act.Ensure(checkEntryName(name)).Get[string](0)
	info, err := os.Lstat(from)
	if err != nil || !info.IsDir() {
		return fmt.Errorf("skill 源目录不存在或不是目录: %s", from)
	}
	entries, err := os.ReadDir(from)
	if err != nil {
		return err
	}
	files := skillWriteFiles{}
	for _, entry := range entries {
		if entry.Name() == "SKILL.md" {
			if entry.Type()&os.ModeSymlink != 0 || !entry.Type().IsRegular() {
				return fmt.Errorf("skill 源目录必须严格扁平，不允许子目录或符号链接: %s", entry.Name())
			}
			continue
		}
		if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("skill 源目录必须严格扁平，不允许子目录或符号链接: %s", entry.Name())
		}
		data, err := os.ReadFile(filepath.Join(from, entry.Name()))
		if err != nil {
			return err
		}
		files[entry.Name()] = data
	}
	data, err := os.ReadFile(filepath.Join(from, "SKILL.md"))
	if err != nil {
		return err
	}
	files["SKILL.md"] = data
	act.Assert(validateSkillFiles(files, name))
	if scope != "" {
		return fmt.Errorf("import 仅支持 global 分区")
	}
	return importSkillFilesPayload(scope, name, files)
}

// importSkillFilesPayload 是两种导入入口共享的校验、配额、原子写入与索引重建。
func importSkillFilesPayload(scope, name string, files skillWriteFiles) error {
	if scope != "" {
		return fmt.Errorf("import 仅支持 global 分区")
	}
	if err := validateSkillFiles(files, name); err != nil {
		return err
	}
	if getSkillIn(scope, name) == nil {
		var n int64
		cf.DB().QueryRow(`SELECT COUNT(*) FROM skill WHERE scope = ?`, scope).Scan(&n)
		if n >= skillQuota {
			return fmt.Errorf("skill 条目已达上限 %d，请删除或合并现有条目", skillQuota)
		}
	}
	if err := writeSkillFilesAtomic(scope, name, files); err != nil {
		return err
	}
	rebuildSkillIndex(scope)
	return nil
}

// saveSkillFiles 保存正文与附件：attachments=nil 保留现有附件，非 nil（含空 map）整目录替换。
func saveSkillFiles(scope, name, description, body string, attachments map[string]string) error {
	name = act.Ensure(checkEntryName(name)).Get[string](0)
	description = act.Ensure(checkEntryDesc(description)).Get[string](0)
	if getSkillIn(scope, name) == nil {
		var n int64
		cf.DB().QueryRow(`SELECT COUNT(*) FROM skill WHERE scope = ?`, scope).Scan(&n)
		if n >= skillQuota {
			return fmt.Errorf("skill 条目已达上限 %d，请删除或合并现有条目", skillQuota)
		}
	}
	if attachments == nil {
		attachments = make(map[string]string)
		dir := skillBodyDir(scope, name)
		files, err := listSkillAttachmentsChecked(dir)
		if err != nil {
			return err
		}
		for _, file := range files {
			data, err := os.ReadFile(filepath.Join(dir, file))
			if err != nil {
				return err
			}
			attachments[file] = string(data)
		}
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(skillFrontmatter{Name: name, Description: description}); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	files := skillWriteFiles{"SKILL.md": []byte("---\n" + buf.String() + "---\n" + strings.TrimPrefix(body, "\n"))}
	for file, content := range attachments {
		if !validSkillAttachmentName(file) {
			return fmt.Errorf("附件名非法（仅允许扁平附件，不允许路径或 SKILL.md）: %q", file)
		}
		files[file] = []byte(content)
	}
	if err := writeSkillFilesAtomic(scope, name, files); err != nil {
		return err
	}
	rebuildSkillIndex(scope)
	return nil
}

// deleteSkillAttachment 删除单个扁平附件，保留 SKILL.md。
func deleteSkillAttachment(scope, name, file string) error {
	if !validSkillAttachmentName(file) {
		return fmt.Errorf("附件名非法: %q", file)
	}
	dir := skillBodyDir(scope, name)
	info, err := os.Lstat(filepath.Join(dir, file))
	if err != nil {
		if os.IsNotExist(err) {
			return fmt.Errorf("skill %q 的附件 %q 不存在", name, file)
		}
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("skill %q 的附件 %q 不是普通文件", name, file)
	}
	if err := os.Remove(filepath.Join(dir, file)); err != nil {
		return err
	}
	return nil
}
