package serve

import (
	"fmt"
	"os"
	"path/filepath"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// resolveToolScope 把工具的 scope 参数解析为 skill 分区：
// "project" → 项目分区（workdir），"global" → 全局分区（""），其他值（含空）报错。
// scope 必须显式指定，不得依赖默认值。
func resolveToolScope(scope, workdir string) (string, error) {
	switch scope {
	case "project":
		return workdir, nil
	case "global":
		return "", nil
	case "":
		return "", fmt.Errorf("scope 必须显式指定：project（当前项目）或 global（全局分区），不得依赖默认值")
	default:
		return "", fmt.Errorf("scope 只支持 project（当前项目）或 global（全局分区），got %q", scope)
	}
}

// manageSkillArgs 是 skill_manage 工具的入参，按 action 分支取用。
type manageSkillArgs struct {
	Action      string            `json:"action"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Body        string            `json:"body"`
	Scope       string            `json:"scope"`
	From        string            `json:"from"`
	Attachments map[string]string `json:"attachments"`
	Files       []string          `json:"files"`
}

// newManageSkillTool 构造 skill_manage 工具：save/delete/list/import 四种 action。
// 项目分区人人可管理；全局分区的 save/delete 仅 admin 可操作；list 不限。
// import 一律视为 global 分区（仅 admin），不接受 scope 参数（携带即报 invalid）。
// implicit 表示会话 home 是隐式临时 workdir（未绑定项目目录）：仅项目分区拒绝，
// 全局分区管理与 list 放行（merged 视图对临时 workdir 自然只余全局分区）。
func newManageSkillTool(workdir, login string, implicit bool) *tool.Tool {
	return tool.New("skill_manage", "管理 skill：list=列出当前项目+全局分区 skill（名称、描述、分区）；save=创建或更新（SKILL.md 正文及可选扁平附件，覆盖前应先 skill_load）；delete=删除整个 skill，或传 files 删除指定扁平附件（不可恢复，删除前应先确认）；import=从单个 skill 源目录导入全局（仅管理员，name+from，不接受 scope）。项目分区人人可管理；全局分区 save/delete/import 仅管理员。scope 在 save/delete 时必须显式指定。未绑定项目目录时仅支持全局分区管理与 list，项目分区需先绑定项目目录。").
		Params(
			tool.String("action").Desc("操作类型").Enum("save", "delete", "list", "import").Required(),
			tool.String("name").Desc("skill 名称，kebab-case（小写字母/数字/连字符），≤64 字符；save/delete/import 必填"),
			tool.String("description").Desc("一句话描述用途与触发时机，会用于意图匹配；save 必填"),
			tool.String("body").Desc("skill 正文（markdown）；save 必填"),
			tool.Object("attachments").Desc("可选扁平附件：附件纯文件名→文本内容；不允许路径、子目录或 SKILL.md；省略保留现有附件，显式空对象清空附件"),
			tool.String("scope").Desc("分区：project=当前项目，global=全局分区；save/delete 必填；list 忽略；import 不接受"),
			tool.String("from").Desc("import 的单个 skill 源目录（绝对路径，含 SKILL.md）；仅 import 必填"),
			tool.Array("files", tool.String).Desc("delete 可选：要删除的扁平附件纯文件名；省略则删除整个 skill，空数组报错；批量删除不保证原子"),
		).Func(func(a manageSkillArgs) ([]openai.ContentPart, error) {
		if implicit && a.Scope == "project" && (a.Action == "save" || a.Action == "delete") {
			return loadErr("forbidden", "管理项目级 skill 必须先设置项目目录；当前工作目录不是项目目录（未绑定项目）"), nil
		}
		if a.Action == "import" {
			if a.Scope != "" {
				return loadErr("invalid", "import 不接受 scope 参数：import 一律视为 global 分区"), nil
			}
			if !isAdminLogin(login) {
				return loadErr("forbidden", "skill 索引导入仅管理员可操作"), nil
			}
			if a.Name == "" || a.From == "" {
				return loadErr("invalid", "import 需要 name/from 参数（单个 skill 源目录）"), nil
			}
			if err := importSingleSkill("", a.Name, a.From); err != nil {
				return loadErr("invalid", err.Error()), nil
			}
			return loadOK(map[string]any{"name": a.Name}), nil
		}
		switch a.Action {
		case "save":
			return manageSkillSave(workdir, login, a), nil
		case "delete":
			return manageSkillDelete(workdir, login, a), nil
		case "list":
			// merged 视图：当前项目自有条目 + 未被 shadow 的全局条目；
			// 先 rebuild，保证目录迁移/新增/删除反映到列表
			rebuildSkillIndex(workdir)
			items := listMergedSkills(workdir)
			out := make([]map[string]any, 0, len(items))
			for _, it := range items {
				scope := it.Scope
				if scope == "" {
					scope = "global"
				} else {
					scope = "project"
				}
				out = append(out, map[string]any{
					"name":        it.Name,
					"description": it.Description,
					"usage":       it.Usage,
					"scope":       scope,
				})
			}
			return loadOK(map[string]any{"skills": out}), nil
		default:
			return loadErr("invalid", fmt.Sprintf("action 只支持 save/delete/list/import，got %q", a.Action)), nil
		}
	})
}

// manageSkillSave 处理 skill_manage 的 save 分支：admin 校验 + 分区解析 + 写入。
func manageSkillSave(workdir, login string, a manageSkillArgs) []openai.ContentPart {
	scope, err := resolveToolScope(a.Scope, workdir)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	// 项目分区人人可管理，仅全局分区要求 admin
	if scope == "" && !isAdminLogin(login) {
		return loadErr("forbidden", "全局 skill 的修改仅管理员可操作")
	}
	if a.Name == "" || a.Description == "" || a.Body == "" {
		return loadErr("invalid", "save 需要 name/description/body 三个参数")
	}
	name, err := checkEntryName(a.Name)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	desc, err := checkEntryDesc(a.Description)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	if err := saveSkillFiles(scope, name, desc, a.Body, a.Attachments); err != nil {
		return loadErr("invalid", err.Error())
	}
	return loadOK(map[string]any{"name": name, "description": desc})
}

// manageSkillDelete 处理 skill_manage 的 delete 分支：admin 校验 + 跨分区提示 + 删除。
func manageSkillDelete(workdir, login string, a manageSkillArgs) []openai.ContentPart {
	scope, err := resolveToolScope(a.Scope, workdir)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	// 项目分区人人可管理，仅全局分区要求 admin
	if scope == "" && !isAdminLogin(login) {
		return loadErr("forbidden", "全局 skill 的删除仅管理员可操作")
	}
	name, err := checkEntryName(a.Name)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	// 存在性检查基于真实落盘位置（DB 行可能是镜像行，不代表真实存在）
	if !skillExistsOnDisk(scope, name) {
		// 当前分区没有但另一分区有：提示改用对应 scope 重试
		where := ""
		if scope != "" && getSkillIn("", name) != nil {
			where = "该 skill 存在于全局分区，可用 scope=global 重试"
		} else if scope == "" && workdir != "" && getSkillIn(workdir, name) != nil {
			where = "该 skill 存在于项目分区，可用 scope=project 重试"
		}
		return writeNotFound("skill", name, where)
	}
	if a.Files != nil {
		if len(a.Files) == 0 {
			return loadErr("invalid", "files 为空数组；要删除整个 skill 请省略 files")
		}
		seen := make(map[string]bool)
		for _, file := range a.Files {
			if !validSkillAttachmentName(file) {
				return loadErr("invalid", fmt.Sprintf("附件名非法: %q", file))
			}
			if seen[file] {
				continue
			}
			seen[file] = true
			info, err := os.Lstat(filepath.Join(skillBodyDir(scope, name), file))
			if err != nil || !info.Mode().IsRegular() {
				return loadErr("invalid", fmt.Sprintf("附件不存在或不是普通文件: %q", file))
			}
		}
		deleted := make([]string, 0, len(seen))
		for _, file := range a.Files {
			if !seen[file] {
				continue
			}
			seen[file] = false
			if err := deleteSkillAttachment(scope, name, file); err != nil {
				_ = err
				return loadErr("internal", fmt.Sprintf("删除附件失败（已删除 %v）", deleted))
			}
			deleted = append(deleted, file)
		}
		return loadOK(map[string]any{"name": name, "deleted_files": deleted})
	}
	if err := deleteSkillIn(scope, name); err != nil {
		return loadErr("invalid", err.Error())
	}
	return loadOK(map[string]any{"name": name})
}
