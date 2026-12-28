package serve

import (
	"fmt"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// managePrefArgs 是 pref_manage 工具的入参，按 action 分支取用。
type managePrefArgs struct {
	Action string `json:"action"`
	Name   string `json:"name"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	Path   string `json:"path"`
}

// newManagePrefTool 构造 pref_manage 工具：save/delete/list/import 四种 action。
// pref 以 login 作为 DB 键天然隔离，无需额外权限判断；list 列出当前用户全部偏好；
// import 按身份落区：admin 落全局（login=”），普通用户落本人区域。
func newManagePrefTool(login string) *tool.Tool {
	return tool.New("pref_manage", "管理自己的偏好：save=创建或更新（会覆盖同名偏好的正文，title 随每次保存更新）；delete=删除（不可恢复，删除前应先 pref_load 确认）；list=列出当前用户的全部偏好（不含正文）；import=从指定源目录导入（path 参数必填，指向含各 <name>/PREF.md 子目录的目录；admin 落全局，普通用户落本人区域）").
		Params(
			tool.String("action").Desc("操作类型").Enum("save", "delete", "list", "import").Required(),
			tool.String("name").Desc("偏好名称，kebab-case（小写字母/数字/连字符），≤64 字符；save/delete 必填"),
			tool.String("title").Desc("这条偏好的一句话描述，显示在设置页列表中；save 必填"),
			tool.String("body").Desc("偏好正文（markdown）；save 必填"),
			tool.String("path").Desc("import 的源目录路径（绝对路径）；仅 import 时必填"),
		).Func(func(a managePrefArgs) ([]openai.ContentPart, error) {
		switch a.Action {
		case "save":
			return managePrefSave(prefScope(login), a), nil
		case "delete":
			return managePrefDelete(prefScope(login), a), nil
		case "list":
			items := listPrefs(prefScope(login))
			out := make([]map[string]any, 0, len(items))
			for _, it := range items {
				out = append(out, map[string]any{
					"name":   it.Name,
					"title":  it.Title,
					"usage":  it.Usage,
					"source": it.Source,
				})
			}
			return loadOK(map[string]any{"prefs": out}), nil
		case "import":
			if a.Path == "" {
				return loadErr("invalid", "import 需要提供 path 参数（pref 源目录）"), nil
			}
			// admin 导入到全局（login=''），普通用户导入到本人区域
			target := login
			if isAdminLogin(login) {
				target = ""
			}
			return loadOK(map[string]any{"imported": importPrefFiles(target, a.Path)}), nil
		default:
			return loadErr("invalid", fmt.Sprintf("action 只支持 save/delete/list/import，got %q", a.Action)), nil
		}
	})
}

// managePrefSave 处理 pref_manage 的 save 分支：名称/标题校验 + 写入。
func managePrefSave(login string, a managePrefArgs) []openai.ContentPart {
	if a.Name == "" || a.Title == "" || a.Body == "" {
		return loadErr("invalid", "save 需要 name/title/body 三个参数")
	}
	name, err := checkEntryName(a.Name)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	title, err := checkEntryDesc(a.Title)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	if err := savePref(login, name, title, a.Body); err != nil {
		return loadErr("invalid", err.Error())
	}
	return loadOK(map[string]any{"name": name, "title": title})
}

// managePrefDelete 处理 pref_manage 的 delete 分支：删除本人行；
// 共享池有同名时改落墓碑（对本人即彻底删除，共享版不复活）；
// 本人行与共享池都无同名才报 notFound。
// 存在性只看本人行与 admin 共享池——其他普通用户的同名私有 pref 既不能删也不该报成功。
func managePrefDelete(login string, a managePrefArgs) []openai.ContentPart {
	name, err := checkEntryName(a.Name)
	if err != nil {
		return loadErr("invalid", err.Error())
	}
	if getPref(login, name) == nil && !prefShared(name) {
		return writeNotFound("pref", name, "")
	}
	if err := deletePref(login, name); err != nil {
		return loadErr("invalid", err.Error())
	}
	return loadOK(map[string]any{"name": name})
}
